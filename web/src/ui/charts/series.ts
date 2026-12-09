/** CSS colour of a categorical slot (0-based); -1 is the neutral "기타" series. */
export function seriesColor(slot: number): string {
  return slot < 0 ? "var(--series-other)" : `var(--series-${(slot % 8) + 1})`;
}

export interface ChartSeries {
  key: string;
  label: string;
  slot: number;
}
