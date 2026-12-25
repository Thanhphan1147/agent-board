FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/mb ./cmd/mb

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Europe/Paris MB_DB=/data/board.db MB_ADDR=0.0.0.0:3110
WORKDIR /app
COPY --from=build /out/mb /usr/local/bin/mb
EXPOSE 3110
USER 1000:1000
CMD ["mb", "serve"]
