# Tierlist.fm's backup image (backup contract v1): the Postgres 17 client tools,
# supercronic for the schedule and the `backup` command (create, list, verify,
# restore, run). See README "Backups and restore".
FROM postgres:17-alpine
RUN apk add --no-cache coreutils tar supercronic
COPY backup /usr/local/bin/backup
RUN chmod 0755 /usr/local/bin/backup
ENV BACKUP_DIR=/backups
WORKDIR /tmp
ENTRYPOINT []
CMD ["backup", "run"]
