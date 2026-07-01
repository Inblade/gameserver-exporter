# --- build stage ---
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gameserver-exporter .

# --- runtime stage ---
FROM gcr.io/distroless/static:nonroot
LABEL org.opencontainers.image.source="https://github.com/Inblade/gameserver-exporter"
LABEL org.opencontainers.image.description="Multi-target Prometheus exporter for game servers (TCP, Steam A2S, Minecraft SLP)"
COPY --from=build /out/gameserver-exporter /gameserver-exporter
USER nonroot:nonroot
EXPOSE 9116 9117
ENTRYPOINT ["/gameserver-exporter"]
