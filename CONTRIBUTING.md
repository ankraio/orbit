# Contributing

Issues and pull requests are welcome.

- Read [AGENTS.md](AGENTS.md) for the conventions: Go for the API and desktop worker, Next.js/React/TypeScript for the
  frontend, and no simulated model replies or desktop state in product code.
- Before opening a pull request, run `cd backend && go test -race ./...` for Go changes and
  `cd frontend && npm run build` for frontend changes.
- Never commit credentials, `.env` files or anything under `.data/`.

By submitting a contribution you agree that it is licensed under the Apache License 2.0, the license of this project.
