import { EyeOff } from "lucide-react";

export function JsonViewer({ value, sensitive, empty = "No data" }: { value: unknown; sensitive?: boolean; empty?: string }) {
  if (sensitive) {
    return (
      <p className="flex items-center gap-2 text-sm text-ink-2">
        <EyeOff className="size-4 text-ink-3" /> Marked sensitive: not shown in the console.
      </p>
    );
  }
  if (value === undefined || value === null || (typeof value === "object" && Object.keys(value as object).length === 0)) {
    return <p className="text-sm text-ink-3">{empty}</p>;
  }
  return (
    <pre className="max-h-80 overflow-auto rounded-md border border-line bg-sunken p-3 font-mono text-xs leading-relaxed text-ink-2">
      {JSON.stringify(value, null, 2)}
    </pre>
  );
}
