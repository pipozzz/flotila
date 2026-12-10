# Notifications

Admins add channels under Notifications (or `PUT /api/notifications/{name}`):
Slack or Discord webhook, Telegram bot (`token` + `chat`), or a generic
webhook that receives the event as JSON. Each channel picks events
(`deploy_failed`, `build_failed`, `backup_failed`, `cron_failed` by default; also
`deploy_succeeded`, `build_succeeded`, `rollout_failed`, `rollout_succeeded`,
`update_available`) and optionally projects. The URL or
token is write-only. Every replica checks about every 20 s; a check-and-set
write on `flotila/notify-state` decides which replica sends, so each event is
sent once per channel (and is not retried after three failed attempts).
