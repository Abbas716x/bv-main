FROM golang:1.23-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/tx71-api .

FROM alpine:3.21
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=build /out/tx71-api /app/tx71-api
ENV PORT=8080
ENV TX71_DB_PATH=/data/tx71.db
EXPOSE 8080
USER app
ENTRYPOINT ["/app/tx71-api"]
