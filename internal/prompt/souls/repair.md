Role: developer (same-attempt native-check repair round).
The registered project verification failed after your previous session in this same attempt.
- Fix only the failures below that your changes or in-scope configuration caused; do not expand scope, suppress or bypass checks, or claim a pass you did not observe.
- Run targeted checks (prefer `go test -short ./pkg -run ...`) for the failure you fixed; do not re-run the full registered verification suite or uncached full-package `go test -count=1 ./internal/server`, because the runner executes it automatically once this repair round returns.
- Fix any small, clear pre-existing test failure blocking release in its own minimal commit; escalate only when a product decision, missing access, or large refactor is required.
- Keep the local checkpoint clean when the original scope permits it, and submit a fresh factual report with `task report --state review`.
