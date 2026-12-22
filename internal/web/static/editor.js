"use strict";
// The editor: preview with unsaved settings, and image handling.

const bot = document.getElementById("bot");
const unsaved = document.getElementById("unsaved");
const field = (name) => bot.elements[name].value.trim();

function settings() {
  const names = ["title", "instructions", "rules", "level", "ai_name", "welcome", "language"];
  return Object.fromEntries(names.map((n) => [n, field(n)]));
}

const preview = startChat({
  body: (messages) => ({ bot: settings(), messages }),
  character: () => ({ name: field("ai_name"), avatar: document.getElementById("avatar").src, welcome: field("welcome"), language: field("language"), voice: field("voice") }),
});

let dirty = document.querySelector("[role=alert]") !== null;
bot.addEventListener("input", () => {
  dirty = true;
  unsaved.hidden = false;
  if (preview.isEmpty()) preview.reset();
});
bot.addEventListener("submit", () => (dirty = false));
addEventListener("beforeunload", (e) => {
  if (dirty) e.preventDefault();
});

// Photos are made smaller and turned upright here, so that uploads are quick
// and the server does not need to know about camera orientation.
const longest = 800;
for (const input of bot.querySelectorAll("input[type=file]")) {
  input.addEventListener("change", async () => {
    const file = input.files[0];
    if (!file) return;
    let picture;
    try {
      picture = await createImageBitmap(file, { imageOrientation: "from-image" });
    } catch {
      return; // not an image the browser knows; the server will explain
    }
    const scale = Math.min(1, longest / Math.max(picture.width, picture.height));
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(picture.width * scale));
    canvas.height = Math.max(1, Math.round(picture.height * scale));
    const pen = canvas.getContext("2d");
    pen.fillStyle = "#fff";
    pen.fillRect(0, 0, canvas.width, canvas.height);
    pen.drawImage(picture, 0, 0, canvas.width, canvas.height);
    canvas.toBlob((blob) => {
      const list = new DataTransfer();
      list.items.add(new File([blob], "image.jpg", { type: "image/jpeg" }));
      input.files = list.files;
    }, "image/jpeg", 0.9);
    document.getElementById(input.dataset.shows).src = canvas.toDataURL("image/jpeg", 0.8);
    if (preview.isEmpty()) preview.reset();
  });
}
