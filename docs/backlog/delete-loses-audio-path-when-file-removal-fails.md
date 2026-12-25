---
worth: maybe
where: app/youtube/service.go:Service.RemoveEntry
added: 2026-12-25
---
# A repeated DELETE can't remove an audio file the first one failed to remove

`Service.RemoveEntry` deletes the records first and then the audio files, and the records hold the only
copy of the paths. When `os.Remove` fails with anything but "not exist", for example on permissions, the
DELETE answers 500 and the log names the file. Until the video is downloaded again, a retry has no path to
remove. It answers 200 if it removes a combined entry, or 404 if none remains. Any files left behind can
still be served and may need manual cleanup.

Removing the files first is one option. It needs a separate scan for the paths, one without the `keep`
limit, and a database failure after it leaves the feed with an entry whose audio is gone. The other is to
keep the failed paths in the database until the removal succeeds. Nobody has ruled on whether either is
worth it.

Surfaced by a revmux round on the fix for #187. The order is older than that fix.
