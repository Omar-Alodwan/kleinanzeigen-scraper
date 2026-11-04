FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /dealz ./cmd/dealz && mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /dealz /dealz
COPY --from=build --chown=nonroot:nonroot /data /data
ENV LISTEN=0.0.0.0:8080 DB_PATH=/data/dealz.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/dealz"]
