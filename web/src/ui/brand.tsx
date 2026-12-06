import { cn } from "../lib/utils";

/**
 * Distinct geometric brand mark for ez-code (separate from Lucide <Terminal /> used for AI avatars).
 */
export function EzMark({ className, size = 18 }: { className?: string; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cn("shrink-0", className)}
    >
      <rect x="2" y="2" width="20" height="20" rx="6" fill="currentColor" fillOpacity="0.14" />
      <path
        d="M7.5 9.25L11.25 12L7.5 14.75"
        stroke="currentColor"
        strokeWidth="2.1"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M12.75 15H16.75"
        stroke="currentColor"
        strokeWidth="2.1"
        strokeLinecap="round"
      />
      <circle cx="16.25" cy="8.75" r="1.6" fill="currentColor" />
    </svg>
  );
}
