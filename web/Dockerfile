FROM node:22-alpine AS builder

WORKDIR /app
COPY web/package.json web/package-lock.json* ./
RUN npm install --registry=https://registry.npmmirror.com

COPY web/ .
RUN npm run build

FROM nginx:alpine

ENV BACKEND_HOST=kb-gateway \
    BACKEND_PORT=18180 \
    NGINX_ENVSUBST_FILTER="BACKEND_HOST|BACKEND_PORT"

COPY --from=builder /app/dist /usr/share/nginx/html
COPY web/nginx.conf.template /etc/nginx/templates/default.conf.template

EXPOSE 80

CMD ["nginx", "-g", "daemon off;"]
