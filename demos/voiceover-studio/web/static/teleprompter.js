// Teleprompter: scrolls the script text with requestAnimationFrame.
(function () {
  "use strict";
  var script = document.getElementById("script");
  var view = document.getElementById("tp-view");
  var text = document.getElementById("tp-text");
  var toggle = document.getElementById("tp-toggle");
  var reset = document.getElementById("tp-reset");
  var speed = document.getElementById("tp-speed");
  var size = document.getElementById("tp-size");
  if (!script || !view) return;

  var running = false;
  var last = 0;
  var pos = 0; // fractional scroll position in pixels

  function sync() {
    text.textContent = script.value; // textContent: the script is never parsed as HTML
  }

  function frame(now) {
    if (!running) return;
    var dt = (now - last) / 1000;
    last = now;
    pos += Number(speed.value) * dt; // speed is pixels per second
    view.scrollTop = pos;
    if (view.scrollTop + view.clientHeight >= view.scrollHeight - 1 && pos > 0) {
      stop();
      return;
    }
    requestAnimationFrame(frame);
  }

  function start() {
    running = true;
    pos = view.scrollTop;
    last = performance.now();
    toggle.textContent = "Pause";
    view.classList.add("running");
    requestAnimationFrame(frame);
  }

  function stop() {
    running = false;
    toggle.textContent = "Start";
    view.classList.remove("running");
  }

  toggle.addEventListener("click", function () {
    if (running) stop(); else start();
  });
  reset.addEventListener("click", function () {
    pos = 0;
    view.scrollTop = 0;
  });
  size.addEventListener("input", function () {
    text.style.fontSize = size.value + "px";
  });
  script.addEventListener("input", sync);

  text.style.fontSize = size.value + "px";
  sync();
})();
