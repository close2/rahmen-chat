"use strict";
// Reads text aloud with the voices of the device.

// Browsers do not say whether a voice is female or male, so go by the names
// used by Windows, macOS, iOS, Android and Chrome.
const voiceNames = {
  female: /\b(female|anna|katja|hedda|petra|helena|marlene|vicki|seraphina|amala|zira|jenny|aria|samantha|karen|hazel|susan|libby|sonia|monica|mónica|paulina|laura|elvira|dalia|amelie|amélie|audrey|denise|hortense|julie|virginie|eloise|alice|federica|elsa|isabella)\b/i,
  male: /\b(male|stefan|conrad|markus|yannick|martin|killian|florian|daniel|david|mark|guy|ryan|george|alex|jorge|pablo|alvaro|álvaro|juan|diego|thomas|nicolas|henri|paul|claude|luca|cosimo)\b/i,
};
const languageOf = (voice) => voice.lang.toLowerCase().split(/[-_]/)[0];

// Returns {voice, matches}: a voice of the device rather than one that sends
// the text to the browser's maker, and if possible with the wanted sound.
function findVoice(voices, language, sound) {
  const other = sound === "male" ? "female" : "male";
  const score = (v) =>
    (v.localService ? 4 : 0) + (voiceNames[sound].test(v.name) ? 2 : 0) - (voiceNames[other].test(v.name) ? 2 : 0) + (v.default ? 1 : 0);
  const voice = voices.filter((v) => languageOf(v) === language).sort((a, b) => score(b) - score(a))[0];
  return { voice, matches: Boolean(voice) && voiceNames[sound].test(voice.name) };
}

let finished = null; // tells the button of the text being read
let reading = 0;

function stopReading() {
  reading++;
  speechSynthesis.cancel();
  finished?.();
  finished = null;
}

// Starts reading and returns true, or false if there is no suitable voice: a
// French voice reading German would teach a wrong pronunciation.
function readAloud(text, language, sound, onEnd) {
  stopReading();
  const voices = speechSynthesis.getVoices();
  const { voice, matches } = findVoice(voices, language, sound);
  if (voices.length && !voice) return false;
  // Some browsers stop in the middle of long texts, so read by sentence. A dot
  // after a number may belong to a date.
  const parts = text.match(/[^\n]+?([^\d\s][.!?…]+["“”»]?(?=\s|$)|$)/gm)?.filter((part) => part.trim()) ?? [];
  if (!parts.length) return true;
  const mine = reading;
  finished = onEnd;
  const last = parts.length - 1;
  parts.forEach((part, i) => {
    const u = new SpeechSynthesisUtterance(part.trim());
    if (voice) u.voice = voice;
    u.lang = voice?.lang ?? language;
    u.rate = 0.9; // for learners
    if (!matches && sound === "male") u.pitch = 0.8;
    const end = () => {
      if (mine === reading) stopReading();
    };
    u.onerror = end;
    if (i === last) u.onend = end;
    speechSynthesis.speak(u);
  });
  return true;
}

// Some browsers load the voices only when asked for the first time.
window.speechSynthesis?.getVoices();
if (window.speechSynthesis) addEventListener("pagehide", stopReading);
