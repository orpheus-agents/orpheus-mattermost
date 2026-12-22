FROM golang:1.27.5-bookworm
WORKDIR /app
ARG ORPHEUS_UID=1000
ARG ORPHEUS_GID=1000
ENV HOME=/home/orpheus
RUN mkdir -p /go/pkg/mod "$HOME/.cache/go-build" && chown -R "${ORPHEUS_UID}:${ORPHEUS_GID}" /go "$HOME"
ENV GOCACHE=/home/orpheus/.cache/go-build
USER ${ORPHEUS_UID}:${ORPHEUS_GID}
CMD ["go", "run", "./cmd/orpheus-mattermost", "serve"]
