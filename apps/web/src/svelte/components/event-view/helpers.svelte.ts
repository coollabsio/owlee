import type { Frame } from "@/lib/api";
import type { ProcessingError } from "@/lib/api";
export function minifiedLocation(minified: NonNullable<Frame["minified"]>) {
  if (minified.kind === "proguard") {
    return `Resolved with a ProGuard mapping. Obfuscated: ${minified.url}.${minified.function ?? "?"}${minified.lineno != null ? ` line ${minified.lineno}` : ""}`;
  }
  const where = [minified.absPath ?? minified.url, minified.lineno, minified.colno]
    .filter((part) => part != null)
    .join(":");
  return `Resolved with a source map. Minified: ${minified.function ? `${minified.function} at ` : ""}${where}`;
}
export const PROCESSING_TEXT: Record<ProcessingError["type"], (error: ProcessingError) => string> = {
  js_no_source: (error) => `No source map for ${error.url} (debug ID ${error.debugId}).`,
  js_invalid_source: (error) => `The source map for ${error.url} has no mapping at the error position.`,
  js_too_many_sources: (error) =>
    `This event names more than 10 source maps. Frames of ${error.url} were not resolved.`,
  proguard_missing_mapping: (error) => `No ProGuard mapping with UUID ${error.debugId}. Java frames stay obfuscated.`,
};
