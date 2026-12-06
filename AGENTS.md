# Orbit

Use Go for the API and desktop worker and Next.js/React/TypeScript for the frontend. Preserve Ankra /next Ink tokens and Inter; character artwork is CSS-native. Never add simulated model replies or desktop state to product code.

For Ankra changes, read ankra-platform-principles and the relevant ankra-* skills first. Kubernetes changes go through Ankra/GitOps. CI uses Ankra Pipelines. Never commit credentials or publish a runtime image with a mutable deployment reference.

Run `cd backend && go test -race ./...` for API changes and `cd frontend && npm run build` for frontend changes. `node scripts/smoke.mjs` mutates the local agent workspace and is for the local development environment only.
