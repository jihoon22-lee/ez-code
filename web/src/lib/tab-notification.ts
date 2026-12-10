// A notification from the open tab. `new Notification()` is not allowed
// everywhere: on Android Chrome the constructor throws `TypeError: Illegal
// constructor` and only ServiceWorkerRegistration.showNotification() works.
// This tries the constructor, falls back to the registration, and never lets a
// failure escape into the caller (a React effect).

export interface TabNotificationEnv {
  /** The page's Notification constructor, when the browser has one. */
  Notification?: (new (title: string, options?: NotificationOptions) => unknown) | undefined;
  /** The page's service worker container, when there is one. */
  serviceWorker?: { getRegistration?: () => Promise<{ showNotification: (title: string, options?: NotificationOptions) => Promise<void> } | undefined> } | undefined;
}

function browserEnv(): TabNotificationEnv {
  return {
    Notification: typeof Notification === "undefined" ? undefined : Notification,
    serviceWorker: typeof navigator === "undefined" ? undefined : navigator.serviceWorker,
  };
}

/** Shows a notification from the tab; does nothing, and throws nothing, when it cannot. */
export function showTabNotification(title: string, options: NotificationOptions, env: TabNotificationEnv = browserEnv()): void {
  if (!env.Notification) return;
  try {
    new env.Notification(title, options);
    return;
  } catch {
    // Illegal constructor: fall through to the registration.
  }
  try {
    const found = env.serviceWorker?.getRegistration?.();
    if (!found) return;
    void Promise.resolve(found)
      .then((registration) => registration?.showNotification(title, options))
      .catch(() => {});
  } catch {
    // getRegistration threw: nothing more to try.
  }
}
