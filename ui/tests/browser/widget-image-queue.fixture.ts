import { createWidgetImageQueue } from "../../app/utils/widgetImageQueue";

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
