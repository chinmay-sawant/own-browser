export GOWORK := off

.PHONY: lint test run

lint:
	@files=$$("$(shell go env GOROOT)/bin/gofmt" -l .) || exit 1; \
	if [ -n "$$files" ]; then \
		printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; \
	fi
	go vet ./...

# On Linux the native renderer needs X11 even for a display-list test.
test:
	@set -eu; \
	log=$$(mktemp); trap 'rm -f "$$log"' EXIT; \
	set -- go test -count=1 -v ./...; \
	if [ "$$(uname -s)" = Linux ] && [ -z "$${DISPLAY:-}" ]; then \
		set -- xvfb-run -a "$$@"; \
	fi; \
	"$$@" >"$$log" 2>&1 || { cat "$$log"; exit 1; }; \
	cat "$$log"; \
	for test in TestLiteralDocument TestResizeRoundTrip TestReaderNavigation TestLateResponse TestFinalDocument; do \
		grep -q "^--- PASS: $$test " "$$log" || { echo "Missing pass for $$test"; exit 1; }; \
	done

run:
	go run ./cmd/own-browser
