set -a && source .env && set +a


go tool goose -dir migrations postgres "$DATABASE_URL" up
go tool goose -dir migrations postgres "$DATABASE_URL" status

The commands you'll actually use:

Command	Effect
status	what's applied, what's pending
up	apply all pending
down	roll back one
up-by-one	apply one
redo	down then up — your edit-and-retest loop while developing
