// Registrar is the part of navigator.serviceWorker that registerWorker uses.
export interface Registrar {
  register(url: string, options?: { scope?: string; updateViaCache?: "all" | "imports" | "none" }): Promise<unknown>;
}

export const workerURL = "/sw.js";

// registerWorker registers the page's service worker, which is what lets
// Chrome install the page as the hopper app. The worker caches nothing, and
// updateViaCache "none" keeps the browser from caching the worker itself. It
// resolves false where there is no service worker, as on a page that is not
// a secure context.
export async function registerWorker(registrar: Registrar | undefined): Promise<boolean> {
  if (!registrar) return false;
  try {
    await registrar.register(workerURL, { scope: "/", updateViaCache: "none" });
    return true;
  } catch (e) {
    console.warn("hopper: could not register the service worker", e);
    return false;
  }
}
