"use strict";

// The width switch changes a class on the frames box. The classes set the width
// in app.css. The script touches no prototype content.
const box = document.querySelector("[data-frames]");
const buttons = document.querySelectorAll("button[data-width]");

function setWidth(width) {
  box.classList.remove("w1280", "w390");
  box.classList.add("w" + width);
  for (const b of buttons) b.setAttribute("aria-pressed", String(b.dataset.width === width));
}

for (const b of buttons) b.addEventListener("click", () => setWidth(b.dataset.width));
