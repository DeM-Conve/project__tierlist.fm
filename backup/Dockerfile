# Tierlist.fm's backup image (backup contract v1): the Postgres 17 client tools,
# supercronic for the schedule and the `backup` command (create, list, verify,
# restore, run; Go, standard library only). See README "Backups and restore".
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /backup .

FROM postgres:17-alpine
RUN apk add --no-cache supercronic
COPY --from=build /backup /usr/local/bin/backup
ENV BACKUP_DIR=/backups
WORKDIR /tmp
ENTRYPOINT []
CMD ["backup", "run"]
