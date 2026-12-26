# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin harness_ok: a harness in Python, on the callbacks of llm and tools
alone (07-c4-plugin-sdk.md section 6). It does what examples/harness-remote does in Go, so that one suite
holds both.
"""

import json
import time
from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import harnesses_v0, llm_v0, tools_v0

LAST_WORDS = "Answer now with what is known."


@dataclass
class Config:
    name: str = "harness-ok"


class Refused(Exception):
    """What the kernel refuses a request with: the kernel knows which cap of the run it was."""

    def __init__(self, refusal):
        super().__init__("the model was refused")
        self.last = refusal.HasField("cap") or refusal.HasField("budget")


class Late(Exception):
    """The wrap-up came while the model answered."""


class Turn:
    """One call of run. Its generators yield the steps, each of which the kernel takes before they go on."""

    def __init__(self, ctx, request):
        self.request = request
        self.llm = ctx.llm.with_handle(request.run.secret)
        self.tools = ctx.tools.with_handle(request.run.secret)
        self.soon = time.monotonic() + (request.budget.deadline_nanos - request.budget.wrap_up_nanos) / 1e9
        self.asked = 0
        self.messages = []
        system = f"{request.persona}\n\n{request.rules}".strip()
        if system:
            self.say("system", system)
        for turn in request.history.turns:
            self.say("user", text(turn.first_message))
            self.say("assistant", turn.answer)
        self.say("user", text(request.first_message))
        self.offered = [llm_v0.ToolSpec(name=s.name, description=s.description, params=s.params) for s in self.tools.specs()]

    def say(self, role, words, **more):
        self.messages.append(llm_v0.Message(role=role, text=words, **more))

    def step(self, **what):
        return harnesses_v0.Step(run=self.request.run.id, **what)

    def ask(self, until=None, **more):
        """ask makes one request, and returns the message of the model."""
        began, words, calls = time.monotonic(), "", {}
        answer = self.llm.stream(self.request.tiers.lowest, llm_v0.Request(messages=self.messages, **more))
        ended = False
        while not ended:
            if until is not None and time.monotonic() >= until:
                self.llm.stop(answer)
                raise Late
            chunks, ended, refusal = self.llm.next(answer)
            for chunk in chunks:
                words += chunk.text
                for part in chunk.tool_calls:
                    call = calls.setdefault(part.index, llm_v0.ToolCall())
                    call.id, call.name = call.id or part.id, call.name or part.name
                    call.arguments += part.arguments
        if refusal.ByteSize():
            raise Refused(refusal)
        self.asked += 1
        took = int((time.monotonic() - began) * 1e9)
        yield self.step(model_call=harnesses_v0.ModelCall(request=self.asked, tier=self.request.tiers.lowest, took_nanos=took))
        return llm_v0.Message(role="assistant", text=words, tool_calls=[calls[i] for i in sorted(calls)])

    def last(self, by):
        """last asks once more, with no tools, and ends the run with what comes."""
        yield self.step(note=harnesses_v0.Note(kind="answer-now", by="aiops-test/harness-ok", text=LAST_WORDS))
        self.say("user", LAST_WORDS)
        message = yield from self.ask(answer=self.request.answer)
        yield self.answer(message.text, by)

    def answer(self, words, by):
        told = words if self.request.answer and an_object(words) else ""
        return self.step(answer=harnesses_v0.Answer(text=words, json=told, stopped_by=by))


def text(blocks):
    return "\n\n".join(block.text for block in blocks)


def an_object(words):
    try:
        return isinstance(json.loads(words), dict)
    except ValueError:
        return False


@contributes(harnesses_v0.DEFINITION, needs=[llm_v0.LLM, tools_v0.TOOLS], config=Config)
class Loop(harnesses_v0.Harness):
    def registration_name(self, config):
        return config.name

    def registration_spec(self, config):
        is_ = harnesses_v0.Descriptor(id="aiops-test/harness-ok", version="0.1.0", kinds=["investigate", "ask"])
        return harnesses_v0.RegisterSpec(harness=is_)

    def run(self, ctx, request):
        turn, made = Turn(ctx, request), 0
        while True:
            if made >= request.budget.tool_calls:
                return (yield from turn.last("tool-calls"))
            if turn.asked >= request.budget.steps - 1:
                return (yield from turn.last("steps"))
            if request.answer and not turn.offered:
                return (yield from turn.last("done"))
            try:
                message = yield from turn.ask(turn.soon, tools=turn.offered)
            except Late:
                return (yield from turn.last("deadline"))
            except Refused as refused:
                if not refused.last:
                    raise
                return (yield from turn.last("done"))
            turn.messages.append(message)
            if not message.tool_calls:
                if request.answer:
                    return (yield from turn.last("done"))
                yield turn.answer(message.text, "done")
                return
            for call in message.tool_calls:
                arguments = call.arguments or "{}"
                if not an_object(arguments):
                    turn.say("tool", "The arguments are no JSON object.", tool_call_id=call.id)
                    continue
                yield turn.step(tool_call=harnesses_v0.ToolCall(id=call.id, name=call.name, args=arguments))
                result = turn.tools.invoke(call.id, call.name, arguments, "")  # the registry sets the subject of the run
                turn.say("tool", result.body, tool_call_id=call.id)
                yield turn.step(tool_result=harnesses_v0.ToolResult(call_id=call.id))
                made += 1
