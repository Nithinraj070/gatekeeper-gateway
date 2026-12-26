FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod .
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=0.1.0" -o /out/gatekeeper ./cmd/gatekeeper \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/demo ./cmd/demo

FROM scratch AS demo
COPY --from=build /out/demo /demo
USER 65532:65532
EXPOSE 8081
ENTRYPOINT ["/demo"]
CMD ["-listen", "0.0.0.0:8081"]

FROM scratch AS gateway
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/gatekeeper /gatekeeper
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/gatekeeper"]
CMD ["-config", "/config/gatekeeper.json"]
