# Best practices (project-aware)

Stack signals: **Go modules**  
Languages: **Go**

## For humans + Grok
- Small, reviewable changes.
- Tests for non-trivial logic.
- Document public entrypoints and env vars in README.
- Keep AGENTS.md in sync when layout/commands change.

## Stack notes


- Keep packages small; `go test ./...` after behavior changes.

