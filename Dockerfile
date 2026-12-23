# syntax=docker/dockerfile:1
# 최종 이미지는 기본적으로 distroless. gcr.io 에 접근할 수 없는 환경에서는
#   docker build --build-arg RUNTIME_IMAGE=alpine:3.20 .
# 처럼 바꿀 수 있다(비root 숫자 UID 를 쓰므로 어느 쪽이든 동작한다).
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian12:nonroot
# 멀티 스테이지 빌드: go.mod 의 go 버전(1.27.x)에 맞춤
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# 최종 이미지: 정적 바이너리 + 비root (템플릿/마이그레이션은 바이너리에 embed)
FROM ${RUNTIME_IMAGE}
COPY --from=build /out/server /server
USER 65532:65532
EXPOSE 8080
# 헬스체크는 compose 에서 `/server healthcheck` 로 수행
ENTRYPOINT ["/server"]
CMD ["serve"]
