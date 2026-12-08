## Frontend suite asserted against a bundle nothing had built

`scripts/test.sh --fast` ran `npm test` — `tsc --noEmit && node --test tests/*.test.mjs` —
before any build step. At least six frontend test files assert against the compiled
output, reading `web/dist/assets` and `web/dist/index.html`.

In a checkout that already had `dist/` the suite passed, so the ordering was
invisible. In a clean snapshot it reported four artifact failures for a perfectly
good change:

```
ENOENT: no such file or directory, scandir '.../web/dist/assets'   (account-popover)
exit 1                                                             (chat-input-mobile-responsive)
exit 1                                                             (inbox-mark-all-read)
Build dist/index.html must exist after build                       (navigation)
```

### Reach into production

The live-result inspection runs read-only in a fresh snapshot with no `dist/`.
Task `msg_c7809d93-5457-4453-8d35-2691a525ab95` ("enlarge the mobile + button",
a CSS change) failed attempt 4 with `Live result inspection project checks did
not pass` on exactly this signature — `# pass 791 / # fail 4`. The coordinator
read that as a real defect and re-opened implementation twice (attempts 5 and 7)
for styling that was already correct, costing roughly three hours and eight
attempts before the same change finally published on attempt 10.

Reproduced at commit `af5328e`, the commit attempt 4 verified:

| State | Result |
|---|---|
| `dist/` absent (old ordering) | 791 pass, **4 fail** |
| `dist/` built first (new ordering) | 801 pass, **0 fail** |

### Fix

`test.sh --fast` now runs `npm run build` before `npm test`, so the assertions
see the bundle they describe. The non-fast path already built before validating
and was unaffected.

Verified by deleting `web/dist` and running `./scripts/test.sh --fast`: 801/801
pass, all suites green.
