# Two images: "deploy" (the default, the last stage) has only the bot; "test"
# adds the testing commands (DEV_IMPERSONATE) and /eval. Pick one with
# BUILD_TARGET in .env (see compose.yaml).

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orderbot . \
 && mkdir -p /out/data && apk add --no-cache ca-certificates

FROM build AS build-test
RUN CGO_ENABLED=0 go build -tags dev -trimpath -ldflags="-s -w" -o /out/orderbot . \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/eval ./cmd/eval

FROM scratch AS test
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build-test /out/orderbot /out/eval /
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
VOLUME /data
ENTRYPOINT ["/orderbot"]

FROM scratch AS deploy
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/orderbot /
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
VOLUME /data
ENTRYPOINT ["/orderbot"]
