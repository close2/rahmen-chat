"use strict";
// The student's chat page.

const data = JSON.parse(document.getElementById("data").textContent);

startChat({
  body: (messages) => ({ n: messages.length - 1, text: messages.at(-1).text }),
  character: () => data,
  initial: data.messages,
});

const report = (state) => navigator.sendBeacon(location.pathname + "/state", state);
document.addEventListener("visibilitychange", () => report(document.visibilityState));
addEventListener("pagehide", () => report("hidden"));
addEventListener("pageshow", () => report(document.visibilityState));

const ask = document.getElementById("ask");
ask?.querySelector("form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const form = e.target;
  const status = ask.querySelector("[role=status]");
  let ok = false;
  try {
    ok = (await fetch(form.action, { method: "POST", body: new URLSearchParams(new FormData(form)) })).ok;
  } catch {}
  status.textContent = ok ? status.dataset.sent : status.dataset.failed;
  if (ok) form.reset();
});
