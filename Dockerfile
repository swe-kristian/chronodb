FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -o /out/chronodb ./cmd/chronodb

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/chronodb /chronodb
EXPOSE 8080
ENTRYPOINT ["/chronodb", "serve"]
