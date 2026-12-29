// SPDX-License-Identifier: Apache-2.0

// What the pages do beside what the browser does by itself. Every page is whole without this file: it
// then shows the times as they were written, and a person loads it again to see what is new.
//
//   <body data-now="2026-12-29T03:12:00Z">  the clock of the server when it wrote the page
//   <time datetime="…" data-span>03:00 UTC</time>
//                             becomes the time between that moment and now: "12 min"; with
//                             data-span="ago" it is "12 min ago"
//   <main data-watch="15">    asks for the page again every 15 seconds while a person sees it. It never
//                             moves what they read: where the words differ it shows #news. So a page
//                             writes moments, never spans, or it differs from itself each minute.
//   <form data-frozen>        a decision on what the page shows: it closes when the page has news
//   <ol data-live="/ui/…">    one list of a page: server-sent events, of which "step" is one <li> with an id,
//                             which takes the place of the one with that id or goes to the end, and "end"
//                             says that it is over
//   #news, #stale, #left      notices of the class news that the page has, hidden
//   [data-asof]               a <time> that each answer of the server moves, and that is no news

(() => {
  const main = document.querySelector("main");
  const show = (id) => document.getElementById(id)?.removeAttribute("hidden");
  const hide = (id) => document.getElementById(id)?.setAttribute("hidden", "");

  // The words of a page, without the parts that this file changes itself.
  const words = (el) => {
    const copy = el.cloneNode(true);
    copy.querySelectorAll("[data-live], [data-asof], [hidden], .news").forEach((x) => x.remove());
    return copy.textContent.replace(/\s+/g, " ").trim();
  };
  const first = main && words(main);

  // Time, by the clock of the server: that of a phone may be wrong.
  const ahead = Date.parse(document.body.dataset.now) - Date.now();
  const now = () => Date.now() + ahead;
  const span = (ms) => {
    const min = Math.floor(Math.abs(ms) / 60000);
    if (min < 1) return "less than a minute";
    if (min < 60) return `${min}\u00a0min`;
    if (min < 48 * 60) return `${Math.floor(min / 60)}\u00a0h ${min % 60}\u00a0min`;
    return `${Math.floor(min / 1440)}\u00a0days`;
  };
  const tick = () => {
    for (const t of document.querySelectorAll("time[data-span]")) {
      t.title ||= t.textContent;
      t.textContent = `${span(now() - Date.parse(t.dateTime))} ${t.dataset.span}`.trim();
    }
  };
  if (!isNaN(ahead)) {
    tick();
    setInterval(tick, 10000);
  }

  // The steps of an agent, as they come. The browser connects again by itself, with the id of the last one. Where
  // it has given up, as when the server refused it, each look below takes the steps out of the page that it asked
  // for, and connects anew.
  const live = document.querySelector("[data-live]");
  let from, last;
  const put = (step) => {
    const old = document.getElementById(step.id);
    if (!old) live.append(step);
    else if (old.textContent !== step.textContent) old.replaceWith(step);
  };
  const follow = () => {
    const to = new URL(live.dataset.live, location.href);
    if (last) to.searchParams.set("after", last);
    const source = (from = new EventSource(to));
    source.addEventListener("step", (e) => {
      const t = document.createElement("template");
      t.innerHTML = e.data; // of the templates of the server, which escape what a tool or a model said
      put(t.content.firstElementChild);
      last = e.lastEventId;
    });
    source.addEventListener("end", () => {
      source.close();
      from = null;
      show("news");
    });
  };
  if (live) follow();

  // What is new since the page was written.
  const look = async () => {
    if (document.hidden) return;
    try {
      const r = await fetch(location.href, { redirect: "manual", signal: AbortSignal.timeout(10000) });
      if (r.type === "opaqueredirect" || r.status === 401) return show("left"); // no session, or no right
      if (!r.ok) throw new Error(r.statusText);
      const next = new DOMParser().parseFromString(await r.text(), "text/html");
      hide("stale");
      if (from?.readyState === EventSource.CLOSED) {
        next.querySelectorAll("[data-live] > li").forEach(put);
        follow();
      }
      if (words(next.querySelector("main")) !== first) {
        document.querySelectorAll("form[data-frozen] button").forEach((b) => (b.disabled = true));
        return show("news");
      }
      const [asof, was] = [next, document].map((d) => d.querySelectorAll("[data-asof]"));
      if (asof.length === was.length) was.forEach((t, i) => t.replaceWith(asof[i]));
      tick();
    } catch {
      show("stale");
    }
  };
  if (main?.dataset.watch) {
    setInterval(look, main.dataset.watch * 1000);
    document.addEventListener("visibilitychange", look);
  }

  // One press of a button is one request. A page that comes back out of the memory of the browser may ask again.
  document.addEventListener("submit", (e) => {
    if (e.submitter?.formMethod === "dialog") return; // the Enter key in a form that takes a press of a button: it sends nothing
    if (e.target.dataset.sent) e.preventDefault();
    e.target.dataset.sent = "yes";
  });
  addEventListener("pageshow", () => document.querySelectorAll("form[data-sent]").forEach((f) => delete f.dataset.sent));
})();
