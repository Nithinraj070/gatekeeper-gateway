FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd cmd
COPY internal internal
COPY LICENSE /out/licenses/Gatekeeper-LICENSE.txt
COPY third-party/golang-jwt-LICENSE.txt /out/licenses/golang-jwt-LICENSE.txt
RUN cp /usr/local/go/LICENSE /out/licenses/Go-LICENSE.txt && cp /usr/local/go/PATENTS /out/licenses/Go-PATENTS.txt \
 && for m in crypto net sys text; do cp /usr/local/go/src/vendor/golang.org/x/$m/LICENSE /out/licenses/golang.org-x-$m-LICENSE.txt; done
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=1.1.0" -o /out/gatekeeper ./cmd/gatekeeper \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/demo ./cmd/demo

FROM scratch AS demo
COPY --from=build /out/demo /demo
COPY --from=build /out/licenses /licenses
USER 65532:65532
EXPOSE 8081
ENTRYPOINT ["/demo"]
CMD ["-listen", "0.0.0.0:8081"]

FROM scratch AS gateway
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/gatekeeper /gatekeeper
COPY --from=build /out/licenses /licenses
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/gatekeeper"]
CMD ["-config", "/config/gatekeeper.json"]
