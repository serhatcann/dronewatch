# syntax=docker/dockerfile:1
#
# Targets:
#   runtime   the image docker-compose.yml runs: Next.js standalone server on port 3000
#   test      `make test-web`: typecheck and Vitest (never cached by the Makefile)
#   lint      `make lint`: ESLint

FROM node:26.15.0-trixie-slim AS base
ENV NEXT_TELEMETRY_DISABLED=1
WORKDIR /app

FROM base AS deps
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci

FROM deps AS source
COPY . .

FROM source AS test
RUN npm run typecheck && npm test

FROM source AS lint
RUN npm run lint

FROM source AS build
RUN npm run build

# The standalone output holds server.js and only the node_modules it needs.
FROM base AS runtime
ENV NODE_ENV=production HOSTNAME=0.0.0.0 PORT=3000
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
USER node
EXPOSE 3000
CMD ["node", "server.js"]
