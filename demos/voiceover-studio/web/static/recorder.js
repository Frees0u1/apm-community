// Recorder: records the microphone with MediaRecorder and uploads the result.
(function () {
  "use strict";
  var button = document.getElementById("rec-toggle");
  var status = document.getElementById("rec-status");
  if (!button) return;

  var recorder = null;
  var stream = null;
  var chunks = [];
  var timer = null;
  var started = 0;

  // The first supported type wins: webm/opus (Chrome, Firefox), then mp4/aac (Safari).
  function pickType() {
    var types = ["audio/webm;codecs=opus", "audio/webm", "audio/mp4;codecs=mp4a.40.2", "audio/mp4"];
    if (!window.MediaRecorder) return null;
    for (var i = 0; i < types.length; i++) {
      if (MediaRecorder.isTypeSupported(types[i])) return types[i];
    }
    return "";
  }

  function setStatus(msg, state) {
    status.textContent = msg;
    button.dataset.state = state || "idle";
  }

  function tick() {
    var s = Math.floor((Date.now() - started) / 1000);
    setStatus("Recording " + Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0"), "recording");
  }

  function release() {
    clearInterval(timer);
    if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
    stream = null;
  }

  function upload(blob, type) {
    setStatus("Uploading...", "busy");
    button.disabled = true;
    var form = new FormData();
    var name = type.indexOf("mp4") >= 0 ? "take.mp4" : "take.webm";
    form.append("audio", blob, name);
    fetch(button.dataset.url, { method: "POST", body: form })
      .then(function (res) {
        if (!res.ok) {
          return res.text().then(function (t) { throw new Error(t.trim() || res.statusText); });
        }
        return res.text();
      })
      .then(function (html) {
        document.getElementById("recordings").outerHTML = html;
        setStatus("Saved", "idle");
      })
      .catch(function (err) { setStatus("Upload failed: " + err.message, "error"); })
      .then(function () { button.disabled = false; });
  }

  function begin() {
    var type = pickType();
    if (type === null || !navigator.mediaDevices) {
      setStatus("This browser cannot record audio.", "error");
      return;
    }
    navigator.mediaDevices.getUserMedia({ audio: true }).then(function (s) {
      stream = s;
      chunks = [];
      recorder = type ? new MediaRecorder(s, { mimeType: type }) : new MediaRecorder(s);
      recorder.ondataavailable = function (e) { if (e.data.size) chunks.push(e.data); };
      recorder.onstop = function () {
        release();
        var blobType = recorder.mimeType || type || "audio/webm";
        var blob = new Blob(chunks, { type: blobType });
        button.textContent = "Record";
        if (blob.size === 0) { setStatus("No audio was captured.", "error"); return; }
        upload(blob, blobType);
      };
      recorder.start();
      started = Date.now();
      timer = setInterval(tick, 250);
      tick();
      button.textContent = "Stop";
    }).catch(function (err) {
      setStatus("Microphone error: " + err.message, "error");
    });
  }

  button.addEventListener("click", function () {
    if (recorder && recorder.state === "recording") recorder.stop(); else begin();
  });
})();
