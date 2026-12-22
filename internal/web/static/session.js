"use strict";
// The live view: when the server reports a change, fetch this page again and
// replace the parts that differ.

const live = document.getElementById("live");
const offline = document.getElementById("offline");
const atEnd = (box) => box.scrollHeight - box.scrollTop - box.clientHeight < 40;

let timer = 0;
let loading = false;
let again = false;

function changed() {
  if (loading) again = true;
  else timer ||= setTimeout(refresh, 300);
}

async function refresh() {
  timer = 0;
  loading = true;
  try {
    const response = await fetch(location.href);
    if (!response.ok) throw new Error(response.status);
    const page = new DOMParser().parseFromString(await response.text(), "text/html");
    for (const id of ["trouble", "students", "chat"]) {
      const now = document.getElementById(id);
      const next = page.getElementById(id);
      if (!next || now.innerHTML === next.innerHTML) continue;
      const log = now.querySelector("#log");
      const position = log && !atEnd(log) ? log.scrollTop : Infinity;
      const focused = now.contains(document.activeElement) && document.activeElement.id;
      now.replaceChildren(...next.childNodes);
      showFrom(position);
      if (focused) document.getElementById(focused)?.focus();
    }
    document.title = page.title;
    offline.hidden = true;
  } catch {
    offline.hidden = false;
  }
  loading = false;
  if (again) {
    again = false;
    changed();
  }
}

function showFrom(position) {
  const log = document.getElementById("log");
  if (log) log.scrollTop = Math.min(position, log.scrollHeight);
}

function connect() {
  const source = new EventSource(live.dataset.changes);
  source.addEventListener("hello", changed); // also after a lost connection
  source.addEventListener("change", changed);
  source.addEventListener("error", () => {
    offline.hidden = false;
    if (source.readyState === EventSource.CLOSED) setTimeout(connect, 10000);
  });
}

document.getElementById("copy").addEventListener("click", async (e) => {
  const link = document.getElementById("link");
  link.select();
  try {
    await navigator.clipboard.writeText(link.value);
    e.target.textContent = e.target.dataset.done;
  } catch {} // the link is selected and can be copied by hand
});

showFrom(Infinity);
connect();
