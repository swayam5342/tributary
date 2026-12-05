import { useId } from "react";

/** Tributary's mark: water held in storage, drawn in the text colour so it suits either theme. */
export function Mark({ className }: { className?: string }) {
  // Each copy needs its own mask id, or a second one on the page loses its cutouts.
  const mask = useId();
  return (
    <svg viewBox="8 8 48 48" className={className} aria-hidden="true">
      <mask id={mask} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
        <rect x="14" y="18" width="36" height="28" fill="#fff" />
        <ellipse cx="32" cy="46" rx="18" ry="5" fill="#fff" />
        <ellipse cx="32" cy="18" rx="18" ry="5" fill="#fff" />
        <path d="M14 18 A18 5 0 0 0 50 18" fill="none" stroke="#000" strokeWidth="2" />
        <g fill="none" stroke="#000" strokeWidth="3.2" strokeLinecap="round">
          <path d="M13 28.5 Q22.5 24.5 32 28.5 T51 28.5" />
          <path d="M13 37.5 Q22.5 33.5 32 37.5 T51 37.5" />
        </g>
      </mask>
      <rect width="64" height="64" fill="currentColor" mask={`url(#${mask})`} />
    </svg>
  );
}
