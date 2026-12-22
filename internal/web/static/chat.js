"use strict";
// The chat window. startChat takes:
//   body(messages)  what to send to get a reply to the last message
//   character()     {name, avatar, welcome, language, voice} of the AI
//   initial         messages of a conversation to continue

function startChat({ body, character, initial = [] }) {
  const chat = document.getElementById("chat");
  const log = document.getElementById("log");
  const form = document.getElementById("form");
  const input = document.getElementById("input");
  const send = document.getElementById("send");
  const problem = document.getElementById("problem");
  const { url, failed, you, listen, stop, noVoice } = chat.dataset;

  let messages = [];
  let running = null; // AbortController of the reply being written

  function bubble(role, text) {
    const { name, avatar, language } = character();
    const article = document.createElement("article");
    article.className = role;
    if (role === "ai" && avatar) {
      const img = document.createElement("img");
      img.src = avatar;
      img.alt = "";
      article.append(img);
    }
    const box = document.createElement("div");
    const who = document.createElement("b");
    who.textContent = role === "ai" ? name : you;
    const p = document.createElement("p");
    p.lang = language;
    p.textContent = text;
    box.append(who, p);
    if (role === "ai" && window.speechSynthesis) box.append(listenButton(p));
    article.append(box);
    log.append(article);
    log.scrollTop = log.scrollHeight;
    return { article, p };
  }

  function listenButton(p) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "listen";
    const show = (state, label) => {
      button.dataset.state = state;
      button.title = label;
      button.setAttribute("aria-label", label);
    };
    const idle = () => show("", listen);
    idle();
    button.addEventListener("click", () => {
      if (button.dataset.state) return stopReading();
      const { language, voice } = character();
      if (readAloud(p.textContent, language, voice, idle)) show("on", stop);
      else {
        problem.firstElementChild.textContent = noVoice;
        problem.lastElementChild.hidden = true;
        problem.hidden = false;
      }
    });
    return button;
  }

  // Yields {event, data} for each server-sent event in the response.
  async function* events(response) {
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let buffer = "";
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      buffer += value;
      let end;
      while ((end = buffer.indexOf("\n\n")) >= 0) {
        const [, event, data] = buffer.slice(0, end).match(/^event: (.*)\ndata: (.*)$/);
        buffer = buffer.slice(end + 2);
        yield { event, data: JSON.parse(data) };
      }
    }
  }

  async function answer() {
    const control = new AbortController();
    running = control;
    send.disabled = true;
    problem.hidden = true;
    const { article, p } = bubble("ai", "");
    article.classList.add("waiting");
    let error = failed;
    try {
      const response = await fetch(url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body(messages)),
        signal: control.signal,
      });
      if (response.ok) {
        for await (const { event, data } of events(response)) {
          if (event === "text") {
            article.classList.remove("waiting");
            p.textContent += data;
            log.scrollTop = log.scrollHeight;
          } else if (event === "replace") {
            p.textContent = data;
            log.scrollTop = log.scrollHeight;
          } else {
            error = event === "error" ? data : "";
          }
        }
      }
    } catch (e) {
      if (!control.signal.aborted) console.error(e);
    }
    if (control.signal.aborted) return;
    running = null;
    send.disabled = false;
    if (!error && p.textContent) {
      messages.push({ role: "assistant", text: p.textContent });
    } else {
      article.remove();
      problem.firstElementChild.textContent = error || failed;
      problem.lastElementChild.hidden = false;
      problem.hidden = false;
    }
    input.focus();
  }

  form.addEventListener("submit", (e) => {
    e.preventDefault();
    const text = input.value.trim();
    // An unanswered message must be retried before a new one can follow.
    if (!text || running || messages.length % 2) return;
    input.value = "";
    resize();
    messages.push({ role: "user", text });
    bubble("student", text);
    answer();
  });

  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      form.requestSubmit();
    }
  });

  function resize() {
    input.style.height = "auto";
    input.style.height = Math.min(input.scrollHeight + 2, 160) + "px";
  }
  input.addEventListener("input", resize);

  document.getElementById("retry").addEventListener("click", () => {
    if (!running) answer();
  });

  function reset() {
    if (window.speechSynthesis) stopReading();
    running?.abort();
    running = null;
    messages = [];
    log.replaceChildren();
    const { welcome } = character();
    if (welcome) bubble("ai", welcome);
    problem.hidden = true;
    send.disabled = false;
  }

  document.getElementById("reset")?.addEventListener("click", () => {
    reset();
    input.focus();
  });

  reset();
  for (const m of initial) {
    messages.push(m);
    bubble(m.role === "user" ? "student" : "ai", m.text);
  }
  if (messages.length % 2) answer(); // the page was left before the reply came
  return { reset, isEmpty: () => messages.length === 0 };
}
