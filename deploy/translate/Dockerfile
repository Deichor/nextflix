# Build context: deploy/translate/ (see deploy/docker-compose.yml)
# Offline subtitle translation: Mozilla's Firefox models in the Bergamot engine (WebAssembly)
FROM node:24.21.0-alpine3.24 AS builder

WORKDIR /app
COPY package*.json ./
# The package calls itself an ES module, but its worker folder is CommonJS
RUN npm ci --no-audit --no-fund && \
    echo '{"type":"commonjs"}' > node_modules/@browsermt/bergamot-translator/worker/package.json

COPY models.json fetch-models.mjs ./
RUN node fetch-models.mjs

FROM node:24.21.0-alpine3.24

WORKDIR /app
ENV NODE_ENV=production

COPY --from=builder /app/node_modules ./node_modules
COPY --from=builder /app/models ./models
COPY models.json server.mjs text.mjs worker.cjs ./

USER node

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=2s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/health || exit 1

CMD ["node", "server.mjs"]
