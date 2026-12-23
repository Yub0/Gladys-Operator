FROM node:22-alpine

WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --no-audit --no-fund \
    && npm cache clean --force
COPY --chown=node:node fixture.js ./

USER node
CMD ["node", "fixture.js"]
