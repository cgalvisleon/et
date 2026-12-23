# Molde de la imagen de un frontend servido por et/frontend (F-87). Copia este archivo a cmd/<app>-web/Dockerfile de tu
# proyecto y ajusta WEB_DIR (la carpeta del frontend, con package-lock.json) y APP (el cmd). Contexto = la raíz del
# proyecto, filtrada por cmd/<app>-web/Dockerfile.dockerignore (molde: dockerignore de esta carpeta):
#   docker buildx build -f cmd/<app>-web/Dockerfile -t <registro>/<app>-web:<versión> .
# Tres etapas: el build del SPA con npm ci (lock obligatorio), el binario Go con el dist embebido y govulncheck, y una
# imagen scratch sin root con un solo puerto. Nada secreto entra en la imagen: la llave del BFF y la de reCAPTCHA llegan
# por el entorno (Secret de Kubernetes, k8s.yaml).
# 1.26: govulncheck marca en la librería estándar de 1.25 fallos de net/http y crypto corregidos solo en 1.26.x
ARG GO_VERSION=1.26
ARG NODE_VERSION=22

FROM node:${NODE_VERSION}-alpine AS front
ARG WEB_DIR=web
WORKDIR /src
COPY ${WEB_DIR}/package.json ${WEB_DIR}/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ${WEB_DIR}/ ./
# Mismo origen que el gateway: la API relativa a la página; la base de Vite (base: "/app/<app>/") = Config.Path
ARG VITE_URL_API=/api
ENV VITE_URL_API=$VITE_URL_API NODE_OPTIONS=--max-old-space-size=4096
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS builder
ARG TARGETOS
ARG TARGETARCH
ARG APP=web
# Escape: --build-arg GOVULNCHECK=off lo salta (sin red, o un fallo aún sin corrección); por omisión bloquea el build
ARG GOVULNCHECK=on
# govulncheck fijo (v1.11 pide go >= 1.26)
ARG GOVULNCHECK_VERSION=v1.11.0
RUN apk add --no-cache ca-certificates git && update-ca-certificates
ENV CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# go:embed no sale del módulo: el dist va junto al main (//go:embed all:dist)
COPY --from=front /src/dist ./cmd/${APP}/dist
RUN go build -trimpath -ldflags="-s -w" -o /frontend ./cmd/${APP} \
    && if [ "$GOVULNCHECK" = on ]; then GOOS= GOARCH= go run golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION} ./cmd/${APP}; fi

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /frontend /frontend
USER 65532:65532
ENV PORT=3700
EXPOSE 3700
ENTRYPOINT ["/frontend"]
