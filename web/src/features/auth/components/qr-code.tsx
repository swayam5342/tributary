import { useMemo } from "react";
import { encode } from "uqr";

/**
 * A QR code drawn as one SVG path. It's dark on light in both themes, because
 * that's what phone cameras read, so it uses the on-media tokens.
 */
export function QrCode({ text, label }: { text: string; label: string }) {
  const { path, size } = useMemo(() => {
    const { data, size } = encode(text, { border: 2 });
    let path = "";
    data.forEach((row, y) =>
      row.forEach((dark, x) => {
        if (dark) {
          path += `M${x} ${y}h1v1h-1z`;
        }
      }),
    );
    return { path, size };
  }, [text]);

  return (
    <svg
      role="img"
      aria-label={label}
      viewBox={`0 0 ${size} ${size}`}
      shapeRendering="crispEdges"
      className="size-44 rounded-md bg-on-media"
    >
      <path d={path} className="fill-on-media-ink" />
    </svg>
  );
}
