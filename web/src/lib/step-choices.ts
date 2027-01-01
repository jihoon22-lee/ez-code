/**
 * What the reader opened and closed among the steps of a conversation. The
 * pane holds it, above the rows: a row far out of sight is not drawn, and it
 * comes back the way it was left.
 *
 * A line that stands by itself and is open keeps the steps it had when it was
 * opened. The ones that come after it begin a line of their own, so nothing
 * folds away or moves under the reader.
 */
export class StepChoices {
  private open = new Map<string, boolean>();
  private held = new Map<string, readonly [first: string, last: string]>();

  /** What was chosen for a line; undefined while nobody touched it. */
  opened(line: string): boolean | undefined {
    return this.open.get(line);
  }

  /** `steps`: the first and the last one the line stands for. Left out for a line inside an opened group. */
  set(line: string, open: boolean, steps?: readonly [first: string, last: string]): void {
    this.open.set(line, open);
    if (open && steps) this.held.set(line, steps);
    else this.held.delete(line);
  }

  /** An open line begins with this step. */
  begins(step: string): boolean {
    return [...this.held.values()].some(([first]) => first === step);
  }

  /** An open line ends with this step. */
  ends(step: string): boolean {
    return [...this.held.values()].some(([, last]) => last === step);
  }
}

/** The choices of each session, for a pane that shows one session after the other. */
export function createStepChoices(): (session: string) => StepChoices {
  const bySession = new Map<string, StepChoices>();
  return (session) => {
    const known = bySession.get(session) ?? new StepChoices();
    bySession.set(session, known);
    return known;
  };
}
