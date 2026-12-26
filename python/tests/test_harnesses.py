# SPDX-License-Identifier: Apache-2.0
"""A call that is a stream in Python (ADR-041 decision 35, the addition of 2026-12-24 on a remote harness):
the generator of a harness yields its steps, goes on once the kernel has taken each, and learns by its name what
became of one that the kernel did not take.
"""

from __future__ import annotations

from types import SimpleNamespace

import grpc

from aiops_sdk import _calls, _session, errors
from aiops_sdk.defs import harnesses_v0, llm_v0, tools_v0

from test_status import CallAbort, call_transport


def step(**what):
    return harnesses_v0.Step(run="run-1", **what)


def answer(text):
    return step(answer=harnesses_v0.Answer(text=text, stopped_by="done"))


def play(run, *answers):
    """play makes one call of Run on a harness whose method is run, and answers its steps with answers. It
    returns the steps, the transport, and the calls that still run."""

    class Sample(harnesses_v0.Harness):
        pass

    Sample.run = run
    target = _session.Target("contribution", str(harnesses_v0.DEFINITION), Sample(), "sample")
    activation = SimpleNamespace(name="row", active=True, config=None, targets={1: target})
    host = SimpleNamespace(connections={"peer": SimpleNamespace(hello=True, major=True)}, credentials=None, activations={"row": activation},
                           decls=SimpleNamespace(uses=()), log=errors.log, modules=(harnesses_v0,))
    transport = call_transport([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1")])
    request = harnesses_v0.Request(run=harnesses_v0.RunHandle(id="run-1", secret=b"s"), persona="x")
    frames = [harnesses_v0.RunRequest(request=request)] + [harnesses_v0.RunRequest(kept=kept) for kept in answers]
    calls, steps = _calls.Calls(host, 1), []
    try:
        for reply in calls.stream(harnesses_v0.METHODS[0])(iter(frames), transport):
            steps.append(reply.step)
    except CallAbort:
        pass
    return steps, transport, calls.in_flight


TAKEN = harnesses_v0.Kept()


def test_a_harness_yields_its_steps():
    seen = []

    def run(self, ctx, request):
        seen.append(request.persona)
        yield step(message=harnesses_v0.Message(text="so far"))
        yield answer("because")

    steps, transport, left = play(run, TAKEN, TAKEN)
    assert [s.answer.text or s.message.text for s in steps] == ["so far", "because"]
    assert (seen, transport.code, left) == (["x"], None, 0)


def test_a_step_that_is_not_taken_is_told_by_its_name():
    told = []

    def run(self, ctx, request):
        for wrong in (harnesses_v0.StepError, harnesses_v0.EndedError, errors.RemoteError):
            try:
                yield step(message=harnesses_v0.Message(text="x"))
            except wrong as exc:
                told.append(str(exc))
        yield answer("because")

    steps, _, _ = play(run, harnesses_v0.Kept(failed="step", text="it names another run"), harnesses_v0.Kept(failed="ended", text="over"), harnesses_v0.Kept(failed="other", text="away"), TAKEN)
    assert len(steps) == 4 and told[:2] == ["it names another run", "over"] and "away" in told[2]


def test_an_error_of_the_definition_has_its_name():
    def run(self, ctx, request):
        yield step(message=harnesses_v0.Message(text="x"))

    steps, transport, left = play(run, harnesses_v0.Kept(failed="ended", text="over"))
    assert len(steps) == 1 and left == 0
    assert (transport.code, transport.details, dict(transport.trailers)) == (grpc.StatusCode.UNKNOWN, "over", {errors.METADATA_ERROR: "ended"})


def test_a_harness_that_fails_and_one_that_is_no_generator():
    def fails(self, ctx, request):
        raise ValueError("no answer")
        yield

    _, transport, _ = play(fails)
    assert (transport.code, transport.details) == (grpc.StatusCode.UNKNOWN, "no answer")
    _, transport, left = play(lambda self, ctx, request: None)
    assert transport.code is not None and left == 0


def test_the_kernel_may_end_the_call():
    def run(self, ctx, request):
        while True:
            yield step(message=harnesses_v0.Message(text="x"))

    steps, transport, left = play(run, TAKEN)
    assert (len(steps), transport.code, left) == (2, None, 0)


def test_the_clients_have_the_handle():
    asked = []

    class Activation:
        def callback(self, end, ended, definition, method, payload, handle):
            asked.append((definition, method, handle))
            return llm_v0.NextReply(chunks=[llm_v0.Chunk(text="x")], ended=True).SerializeToString()

    llm = llm_v0.Client(Activation(), str(llm_v0.DEFINITION), 1e12, lambda: False).with_handle(b"s")
    chunks, ended, refusal = llm.next(1)
    assert (chunks[0].text, ended, refusal.ByteSize()) == ("x", True, 0)
    assert asked == [("llm@0.1", "Next", b"s")]
    assert [m.name for m in tools_v0.CALLBACKS] == ["Specs", "Invoke"] and [m.name for m in tools_v0.METHODS] == ["Describe", "Invoke"]
