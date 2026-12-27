// Existing Vitest suites assert Korean UI copy while testing browser auto-detection.
// Set the default test browser locale to ko-KR; i18n tests stub navigator.language explicitly.
if (typeof navigator !== "undefined") {
  try {
    Object.defineProperty(navigator, "language", { value: "ko-KR", configurable: true });
    Object.defineProperty(navigator, "languages", { value: ["ko-KR", "ko"], configurable: true });
  } catch {
    /* non-configurable in environments without DOM navigator */
  }
}
