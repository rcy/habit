# syntax=docker/dockerfile:1

FROM golang:1.23 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# modernc.org/sqlite is pure Go, so we can build a fully static binary.
# timetzdata embeds the zoneinfo database so the TZ env var works without OS packages.
RUN CGO_ENABLED=0 go build -tags timetzdata -trimpath -ldflags="-s -w" -o /out/habit . \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/habit /habit
COPY --from=build /out/data /data

# "Today" is computed in this timezone; override with e.g. -e TZ=America/Edmonton
ENV TZ=UTC
EXPOSE 8080
VOLUME /data
ENV PORT=8080
ENTRYPOINT ["/habit", "-db", "/data/events.db"]
