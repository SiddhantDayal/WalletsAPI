FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN go mod tidy && CGO_ENABLED=0 go build -o /walletapi .

FROM alpine:3.21
WORKDIR /app
COPY --from=build /walletapi /app/walletapi
COPY web /app/web
EXPOSE 8080
CMD ["/app/walletapi"]
