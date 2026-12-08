## Detached completion listener started Inbox work during a drain

`runner.EventBus.Publish` dispatches every `AttemptCompletedListener` in its own
goroutine (`internal/runner/events.go`). The Inbox subscriber registered by
`InitScrumEngine` therefore outlives the request that produced the event, and it
gated only on `disableBackgroundInboxUpdates`. Every other background entry point
— the delivery scan, the launch drain, the watchdog cycle — also honours
`inboxStopping`, the signal set by `DrainInboxWorker` on a graceful shutdown and
by every server fixture that asserts deterministic dispatch.

### Observable failure

`TestInitialNativeReleasePreparationPublishesApprovedSource` failed on two of its
scenarios (`initial_verify_stale`, `initial_verify_abort`) when run as one parent
test, while either scenario passed in isolation. The reporting-recovery launch was
reported as "not claimable".

The launch was in fact already `claimed`. A stack trace taken at the conflict
site showed the competing caller was not the test:

```
InitScrumEngine.func3
  handleRunnerAttemptCompleted
    queueInboxTaskReview
      recoverNativeReleaseVerification
        startLiveResultInspection
          startAuthorizedLaunch
            executeQueuedTaskLaunch
              runTaskAgent
                CreateAttempt  -> ErrRequestConflict
```

A completion event emitted by `runnerSvc.Complete` reached the detached
subscriber, which began a review for a fixture that had already stopped the
worker. That re-entered the launch queue and consumed the launch the test was
about to claim, so `CreateAttempt` saw a predecessor that no longer matched.

### Fix

The subscriber now returns early when `inboxStopping` is set, matching the guard
already applied to the delivery scan, the launch drain and the watchdog. No
production behaviour changes outside a drain: `inboxStopping` is set only by
`DrainInboxWorker`, which runs at shutdown.

Verified by reverting only that one condition: the parent test fails again with
the original "not claimable" message, and passes with it restored. The native
release, scrum engine, event bus, watchdog and interruption-recovery suites pass.
