import type { FullResult, Reporter, TestCase, TestResult } from "@playwright/test/reporter";

/**
 * Every live spec skips itself unless its harness set its variable, and a run
 * of skipped tests exits 0. A harness that forgot the variable, or named the
 * wrong one, would then pass without having checked anything. A run exists to
 * run what it names, so a skipped test fails it.
 */
export default class NoSkipsReporter implements Reporter {
  private skipped: string[] = [];

  onTestEnd(test: TestCase, result: TestResult) {
    if (result.status === "skipped") this.skipped.push(test.titlePath().filter(Boolean).join(" › "));
  }

  onEnd(result: FullResult) {
    if (this.skipped.length === 0) return;
    console.error(`\n${this.skipped.length} test(s) were skipped; a run must execute every test it names:`);
    for (const title of this.skipped) console.error(`  - ${title}`);
    console.error("Set the variable the spec asks for (scripts/test-stack does), or do not name the spec.");
    return { status: result.status === "passed" ? ("failed" as const) : result.status };
  }
}
