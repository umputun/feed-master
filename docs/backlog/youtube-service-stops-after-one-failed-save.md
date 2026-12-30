---
worth: yes
where: app/youtube/service.go:Service.Do
added: 2026-12-30
---
# One failed save stops all YouTube downloads until a restart

When `Store.Save` fails for a downloaded entry, for example on a full disk, `procChannels` returns the error
and `Service.Do` returns it too, both on the first check and on every later one. `main` logs one
`[ERROR] youtube processor failed` line and its goroutine ends. The web server goes on, so the service looks
healthy while no channel is checked any more, even after the disk has room again.

The fix is to log the error in `Do` and try again on the next tick, and to return only when the context is
canceled.

Older than the change it surfaced on, a revmux round on #193.
