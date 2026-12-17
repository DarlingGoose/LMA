import { createWidgetImageQueue } from "../../app/utils/widgetImageQueue";
import { acquireWidgetImage } from "../../app/utils/widgetImageResources";

async function run() {
  const queue = createWidgetImageQueue(4);

  let active = 0;
  let peak = 0;
  let completed = 0;

  const jobs = Array.from({ length: 20 }, (_, index) =>
    queue.run(async () => {
      active++;
      peak = Math.max(peak, active);

      await new Promise<void>((resolve) =>
        setTimeout(resolve, 20),
      );

      active--;
      completed++;

      return index;
    }),
  );

  const results = await Promise.all(jobs);

  if (
    peak !== 4 ||
    completed !== 20 ||
    active !== 0 ||
    results.some((value, index) => value !== index)
  ) {
    throw new Error("Image concurrency limit failed");
  }

  // Verify cancellation before a queued request starts.
  const serialQueue = createWidgetImageQueue(1);

  let release!: () => void;

  const blocker = serialQueue.run(
    () => new Promise<void>((resolve) => {
      release = resolve;
    }),
  );

  const controller = new AbortController();
  let executed = false;

  const canceled = serialQueue.run(async () => {
    executed = true;
  }, controller.signal).then(
    () => false,
    (error) => error.name === "AbortError",
  );

  controller.abort();

  if (!(await canceled)) {
    throw new Error("Queued cancellation failed");
  }

  release();
  await blocker;

  if (executed) {
    throw new Error("Canceled request executed");
  }

  // Verify recovery after a rejected request.
  await serialQueue.run(async () => {
    throw new Error("Expected failure");
  }).catch(() => {});

  const recovered = await serialQueue.run(async () => 42);

  if (recovered !== 42) {
    throw new Error("Queue did not recover");
  }

  // Verify already-aborted requests never execute.
  let preAbortedExecuted = false;

  const preAborted = await serialQueue.run(async () => {
    preAbortedExecuted = true;
  }, controller.signal).then(
    () => false,
    (error) => error.name === "AbortError",
  );

  if (!preAborted || preAbortedExecuted) {
    throw new Error("Pre-aborted request executed");
  }

  let resourceRequests = 0;
  let canceledResource = false;
  const load = async (signal: AbortSignal) => {
    resourceRequests++;
    await new Promise(resolve => setTimeout(resolve, 20));
    if (signal.aborted) canceledResource = true;
    return { url: URL.createObjectURL(new Blob(["image"])), mime: "image/png" };
  };
  const first = acquireWidgetImage("user-a:cover:1", load);
  const duplicate = acquireWidgetImage("user-a:cover:1", load);
  await Promise.all([first.promise, duplicate.promise]);
  if (resourceRequests !== 1) throw new Error("Identical resources were fetched twice");
  first.release();
  duplicate.release();
  const changedUser = acquireWidgetImage("user-b:cover:1", load);
  await changedUser.promise;
  changedUser.release();
  if (resourceRequests !== 2) throw new Error("Authorization identity reused private media");
  const visible = Array.from({ length: 6 }, (_, index) => acquireWidgetImage(`user-a:cover:${index}`, load));
  await Promise.all(visible.map(item => item.promise));
  if (resourceRequests !== 8) throw new Error("Six visible resources did not initiate six loads");
  const rerendered = Array.from({ length: 6 }, (_, index) => acquireWidgetImage(`user-a:cover:${index}`, load));
  await Promise.all(rerendered.map(item => item.promise));
  if (resourceRequests !== 8) throw new Error("Unchanged resources reloaded on rerender");
  visible.forEach(item => item.release());
  rerendered.forEach(item => item.release());
  const obsolete = acquireWidgetImage("user-a:cover:obsolete", load);
  obsolete.release();
  await obsolete.promise.catch(() => {});
  if (!canceledResource) throw new Error("Obsolete resource was not canceled");
}

run().then(
  () => {
    document.body.dataset.imageQueueResult = "pass";
  },
  (error) => {
    document.body.dataset.imageQueueResult = "fail";
    document.body.textContent = String(error);
  },
);
