FROM golang:1.26.12 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /pheromone-ctl ./cmd/pheromone-ctl

FROM gcr.io/distroless/static:nonroot
COPY --from=builder /pheromone-ctl /pheromone-ctl
ENTRYPOINT ["/pheromone-ctl"]
