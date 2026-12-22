FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/server ./cmd/server
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -o /server ./cmd/server

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /server /server
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/server"]
