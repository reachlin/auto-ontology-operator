# SPDX-FileCopyrightText: Copyright (c) 2026 reachlin
# SPDX-License-Identifier: Apache-2.0
# Build the operator: go build stage, then a minimal distroless runtime.
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/operator ./cmd

FROM gcr.io/distroless/static:nonroot
COPY --from=builder /out/operator /operator
# The embedded helm chart ships inside the binary (go:embed) — no extra files.
ENTRYPOINT ["/operator"]
