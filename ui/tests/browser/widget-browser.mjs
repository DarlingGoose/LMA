import { createServer } from "vite";
import vue from "@vitejs/plugin-vue";
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { chromium } from "playwright-core";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";
import assert from "node:assert/strict";
import { checkPackageAccessibility } from "./package-accessibility.mjs";
import { mediaFixturePlugin } from "./media-fixture-plugin.mjs";

const uiRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const server = await createServer({
  root: uiRoot,
  configFile: false,
  plugins: [mediaFixturePlugin(), vue()],
  resolve: { alias: { "~": resolve(uiRoot, "app") } },
  server: { host: "127.0.0.1", port: 0 },
});
try {
  await server.listen();
  const address = server.httpServer.address();
  assert.ok(address && typeof address !== "string");
  const chrome = process.env.LMA_TEST_CHROME ||
    (existsSync("/opt/google/chrome/chrome")
      ? "/opt/google/chrome/chrome"
      : chromium.executablePath());
  const url = `http://127.0.0.1:${address.port}/tests/browser/widget.fixture.html`;
  const output = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        url,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    output,
    /data-result="pass"/,
    "generic renderer did not update safely in Chrome",
  );
  const reactiveOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-reactive.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    reactiveOutput,
    /data-reactive-result="pass"/,
    "reactive widget did not cancel and replace stale browser reads",
  );
  const packageOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/package.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    packageOutput,
    /data-package-result="pass"/,
    "sandboxed package controls failed keyboard and accessible DOM checks in Chrome",
  );
  const collectionOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-collection.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) => {
      if (code !== 0) {
        reject(new Error(`Chrome exited ${code}: ${stderr}`));
        return;
      }

      if (!/data-collection-result="pass"/.test(stdout)) {
        process.stderr.write(stderr);
      }

      resolveOutput(stdout);
    });
  });
  assert.match(
    collectionOutput,
    /data-collection-result="pass"/,
    "collection vocabulary failed in Chrome",
  );
  const mobileCollectionOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--window-size=390,844",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-collection.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    mobileCollectionOutput,
    /data-collection-result="pass"/,
    "collection layout failed at mobile width",
  );
  const resourceOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-resource.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    resourceOutput,
    /data-resource-result="pass"/,
    "resource image and file nodes failed in Chrome",
  );
  const mediaOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-media.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  if (!/data-media-result="pass"/.test(mediaOutput)) {
    const failure = mediaOutput.match(/data-media-error="([^"]{0,200})"/)?.[1] || "unknown fixture error";
    throw new Error(`video and PDF nodes failed in Chrome: ${failure}`);
  }
  const galleryOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-gallery.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    galleryOutput,
    /data-gallery-result="pass"/,
    "gallery reader and collection failed in Chrome",
  );
  const mobileMediaOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--window-size=390,844",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-media.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    mobileMediaOutput,
    /data-media-result="pass"/,
    "media nodes failed at mobile width",
  );
  const instanceOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=4000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-instance.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    instanceOutput,
    /data-instance-result="pass"/,
    "widget instance human-agent handoff failed in Chrome",
  );
  const eventOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-event.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    eventOutput,
    /data-event-result="pass"/,
    "event stream ordering and cleanup failed in Chrome",
  );
  const placementOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-placement.fixture.html`,
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", reject);
    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });
  assert.match(
    placementOutput,
    /data-placement-result="pass"/,
    "widget placement or exact document approval failed in Chrome",
  );
  const imageQueueOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(
      chrome,
      [
        "--headless=new",
        "--no-sandbox",
        "--disable-gpu",
        "--disable-dev-shm-usage",
        "--virtual-time-budget=3000",
        "--dump-dom",
        `http://127.0.0.1:${address.port}/tests/browser/widget-image-queue.fixture.html`,
      ],
      {
        stdio: ["ignore", "pipe", "pipe"],
      },
    );

    let stdout = "",
      stderr = "";

    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });

    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });

    child.on("error", reject);

    child.on("close", (code) =>
      code === 0
        ? resolveOutput(stdout)
        : reject(new Error(`Chrome exited ${code}: ${stderr}`)),
    );
  });

  assert.match(
    imageQueueOutput,
    /data-image-queue-result="pass"/,
    "image request queue failed concurrency or cancellation checks",
  );
  const detailsOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(chrome, [
      "--headless=new", "--no-sandbox", "--disable-gpu",
      "--disable-dev-shm-usage", "--virtual-time-budget=3000", "--dump-dom",
      `http://127.0.0.1:${address.port}/tests/browser/widget-details.fixture.html`,
    ], { stdio: ["ignore", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", chunk => { stdout += chunk; });
    child.stderr.on("data", chunk => { stderr += chunk; });
    child.on("error", reject);
    child.on("close", code => code === 0 ? resolveOutput(stdout) : reject(new Error(`Chrome exited ${code}: ${stderr}`)));
  });
  assert.match(detailsOutput, /data-details-result="pass"/, "details selection cleared or failed to load");
  await checkPackageAccessibility(
    chrome,
    `http://127.0.0.1:${address.port}/tests/browser/package.fixture.html`,
  );
  process.stdout.write("Widget renderer browser fixture passed\n");
} finally {
  await server.close();
}
