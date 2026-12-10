/**
 * Whether an error is a code chunk that could not be loaded, which a new
 * deploy causes (the old file names are gone) and only a reload fixes.
 * A bare "Failed to fetch" is not one: it is any request that lost its
 * connection, and a reload message would blame the wrong thing.
 */
export function isChunkLoadError(err: Error): boolean {
  const msg = `${err.name} ${err.message}`.toLowerCase();
  return (
    msg.includes("dynamically imported module") || // Chrome, Firefox
    msg.includes("importing a module script failed") || // Safari
    msg.includes("loading chunk") ||
    msg.includes("loading css chunk") ||
    msg.includes("unable to preload") || // Vite's preload helper
    msg.includes("chunkloaderror")
  );
}
