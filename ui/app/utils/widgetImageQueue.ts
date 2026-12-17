type Job = () => void;

export function createWidgetImageQueue(limit = 4) {
  const capacity = Math.max(1, Math.min(8, limit));
  const pending: Job[] = [];
  let active = 0;

  function drain() {
    while (active < capacity && pending.length) {
      pending.shift()?.();
    }
  }

  function run<T>(
    task: () => Promise<T>,
    signal?: AbortSignal,
  ): Promise<T> {
    return new Promise<T>((resolve, reject) => {
      const abortError = () =>
        new DOMException("Image request canceled", "AbortError");

      if (signal?.aborted) {
        reject(abortError());
        return;
      }

      const cancel = () => {
        const index = pending.indexOf(start);

        if (index !== -1) {
          pending.splice(index, 1);
          reject(abortError());
        }
      };

      const start = () => {
        signal?.removeEventListener("abort", cancel);

        if (signal?.aborted) {
          reject(abortError());
          return;
        }

        active++;

        Promise.resolve()
          .then(task)
          .then(resolve, reject)
          .finally(() => {
            active--;
            drain();
          });
      };

      pending.push(start);
      signal?.addEventListener("abort", cancel, { once: true });
      drain();
    });
  }

  return { run };
}

// Shared by image components in the current frontend runtime.
export const widgetImageQueue = createWidgetImageQueue(4);
