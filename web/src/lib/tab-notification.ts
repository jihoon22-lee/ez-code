// A notification from the open tab. It goes through the service worker
// registration when there is one: desktop Chromium keeps those notifications
// apart from `new Notification()` ones, so only they merge (same tag) with a
// push for the same event, and they carry `data` for the worker's
// notificationclick. `new Notification()` is the fallback (no service worker,
// no registration, or a registration that refuses; on Android Chrome it throws
// `Illegal constructor` anyway). A failure never escapes into the caller (a
// React effect).

interface RegistrationLike {
  showNotification: (title: string, options?: NotificationOptions) => Promise<void>;
}

export interface TabNotificationEnv {
  /** The page's Notification constructor, when the browser has one. */
  Notification?: (new (title: string, options?: NotificationOptions) => unknown) | undefined;
  /** The page's service worker container, when there is one. */
  serviceWorker?: { getRegistration?: () => Promise<RegistrationLike | undefined> } | undefined;
}

function browserEnv(): TabNotificationEnv {
  return {
    Notification: typeof Notification === "undefined" ? undefined : Notification,
    serviceWorker: typeof navigator === "undefined" ? undefined : navigator.serviceWorker,
  };
}

/** Shows a notification from the tab; does nothing, and throws nothing, when it cannot. */
export function showTabNotification(title: string, options: NotificationOptions, env: TabNotificationEnv = browserEnv()): void {
  let found: Promise<RegistrationLike | undefined> | undefined;
  try {
    const pending = env.serviceWorker?.getRegistration?.();
    if (pending) found = Promise.resolve(pending);
  } catch {
    // getRegistration threw: the constructor is all that is left.
  }
  if (!found) {
    construct(title, options, env);
    return;
  }
  void found
    .then(
      async (registration) => {
        if (!registration) return construct(title, options, env);
        try {
          await registration.showNotification(title, options);
        } catch {
          construct(title, options, env);
        }
      },
      // getRegistration rejected: the constructor is all that is left.
      () => construct(title, options, env),
    )
    .catch(() => {});
}

function construct(title: string, options: NotificationOptions, env: TabNotificationEnv): void {
  if (!env.Notification) return;
  try {
    new env.Notification(title, options);
  } catch {
    // Illegal constructor: nothing more to try.
  }
}
