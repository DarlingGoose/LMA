# 24 — Queue follow-up messages in a chat

Depends on: 09, 10, 21, 23. Required before the chat release acceptance in task 16.

Let a user write and enqueue one or more follow-up messages while the assistant is responding. The chat sends them in order, one at a time, only after the previous assistant turn has fully completed. This per-chat message queue is separate from the connector capacity/priority queue in task 15.

## Deliverables

- Keep the composer usable during streaming. A submit while a turn is active adds a pending message to that chat rather than interrupting or changing the in-flight prompt. Show the ordered list, count, intended model/connector choice, and clear `Waiting`, `Sending`, `Paused`, and `Failed` states. Allow edit, reorder, or remove before dispatch, plus pause/resume and clear-all controls. Keyboard and screen-reader use must work.
- Dispatch exactly one queued user message after the active assistant turn reaches a successful final state, including any tool calls and final persistence. The next queued message waits for its own assistant reply before another dispatch. Stopping, cancelling, timing out, or failing the current turn pauses the queue and asks the user to retry, skip, or resume; never automatically treat a partial reply as complete.
- Store queued message text and attachment references in the chat's selected data store, scoped to its project, when persistence is available. Hosted mode uses the hosted store; local mode uses the user's online data connector. Reloading or switching browser tabs must not duplicate or lose pending items. When local mode is configured but its data connector is offline, pending messages exist only in the current browser session, are visibly unsaved, and disappear with that session; the API must not persist them or silently move them to hosted mode.
- Use stable queue item and turn IDs, idempotent dispatch, a per-chat single-active-turn claim, and ordered state transitions so two browser tabs or API pods cannot send the same pending message twice. Bound queue length, message size, attachment count, and total pending bytes. Recheck user/project permissions, model/connector availability, quotas, and file grants immediately before dispatch; a changed or revoked grant pauses the item with a clear reason.
- Snapshot the selected model/connector for each queued message, or label it `follow current chat selection` when the user explicitly chooses that behavior. Show the effective route before sending. Queueing a message does not reserve connector capacity or consume usage minutes; task 15 admission starts when that message actually dispatches. Respect the owner's task priority at that point.
- Define behavior for navigation and disconnects: persisted queues may continue after the user leaves the chat while their selected store and model connector remain online, with a visible status when they return. Unsaved browser-session queues run only while that session is active. Deleting a chat or losing project access cancels its pending messages and revokes their attachment references. Do not make queued drafts visible to shared project members unless that project's explicit collaboration policy permits it.

## Acceptance

- While one assistant response streams, a user queues three messages. They remain editable until dispatch and are sent in FIFO order, each only after the prior assistant reply completes; no two turns for that chat run concurrently.
- A failed, cancelled, or interrupted turn pauses the remaining queue. The user can remove or edit a pending message, resume it, and see exactly which model/connector will receive it.
- Reloading, switching tabs, or routing through a second API pod does not duplicate persisted queue items. A local-mode queue with its data connector offline stays only in the current browser session and creates no server database rows or logs containing its text.
- Revoked project, model, or attachment access blocks dispatch with an actionable state. Queue length and content limits reject excess work without losing earlier queued items.
