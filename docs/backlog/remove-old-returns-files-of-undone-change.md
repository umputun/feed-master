---
worth: later
where: app/youtube/store/store.go:BoltDB.RemoveOld
added: 2026-12-30
---
# RemoveOld returns files to delete when the database kept their records

`RemoveOld` collects the file paths inside the bbolt transaction and returns them even when `Update` fails.
Any error undoes the whole transaction, for example a write that fails on a full disk, so every record
stays, and `Service.removeOld` still deletes the returned files. The database then keeps records that point
to deleted audio. The channel's RSS does not list them, since they are past its limit.

Returning the paths along with an error is intentional ("safer RemoveOld #57"): it was meant for a run where
single records fail to delete. That case has the same problem, since the collected error makes the
transaction fail too.

The fix is to return no paths when `Update` fails. The next cleanup finds the same records again.

Older than the change it surfaced on, a revmux round on #193.
