#!/bin/sh
# Checks the guarantees the schema makes, against a migrated and seeded database:
#   - claims_app has exactly the privileges listed below, down to the column;
#   - claims_dashboard can read the reporting views, whose columns are listed below, and
#     nothing else (ADR 0027);
#   - the audit chain rejects gaps, forks and wrong links, and no role can rewrite it;
#   - the constraints the services rely on hold.
# Each check runs in a transaction that is rolled back, so the data is left as it was.
#
# Usage:
#   go run ./cmd/dev db-check   runs this inside the Compose Postgres container
#   sh scripts/db-check.sh      with OWNER_URL, APP_URL and DASHBOARD_URL set, as CI does
set -eu

OWNER_URL=${OWNER_URL:-postgresql:///claims?user=claims_owner}
APP_URL=${APP_URL:-postgresql:///claims?user=claims_app}
DASHBOARD_URL=${DASHBOARD_URL:-postgresql:///claims?user=claims_dashboard}

# From db/seed/dev.sql.
SEED_POLICY=01930000-0000-7000-8000-000000000001
SEED_MEMBER=01930000-0000-7000-8000-000000000201
SEED_PERIOD=01930000-0000-7000-8000-000000000101
# Created and rolled back by the checks.
CLAIM=ffffffff-0000-7000-8000-000000000001
CLAIM2=ffffffff-0000-7000-8000-000000000002
DOC1=ffffffff-0000-7000-8000-0000000000d1
DOC2=ffffffff-0000-7000-8000-0000000000d2
PART1=ffffffff-0000-7000-8000-0000000000c1
PART2=ffffffff-0000-7000-8000-0000000000c2
MODEL1=ffffffff-0000-7000-8000-0000000000e1
MODEL2=ffffffff-0000-7000-8000-0000000000e2
EXT1=ffffffff-0000-7000-8000-0000000000f1
EXT2=ffffffff-0000-7000-8000-0000000000f2
LINE1=ffffffff-0000-7000-8000-0000000000a1
LINE2=ffffffff-0000-7000-8000-0000000000a2
CLS1=ffffffff-0000-7000-8000-0000000000b1
ADJ1=ffffffff-0000-7000-8000-0000000000b2
ADJ2=ffffffff-0000-7000-8000-0000000000b3
TASK1=ffffffff-0000-7000-8000-0000000000b4
TASK2=ffffffff-0000-7000-8000-0000000000b5
RUN1=ffffffff-0000-7000-8000-0000000000b6
RUN2=ffffffff-0000-7000-8000-0000000000b7
DEC1=ffffffff-0000-7000-8000-0000000000b8
DEC2=ffffffff-0000-7000-8000-0000000000b9

# claims_app's privileges, one table per line, sorted by name. The letters are Postgres ACL
# letters: r SELECT, a INSERT, w UPDATE, d DELETE, D TRUNCATE, x REFERENCES, t TRIGGER.
# +w(...) lists the only columns it may UPDATE. Change this with the GRANTs in a migration.
EXPECTED_GRANTS='adjudication_lines=ra
adjudications=ra
adjustments=ra
agent_messages=ra
agent_runs=ra
audit_events=ra
claim_drafts=ra
claims=ra+w(decided_at,documents_complete_at,status,submitted_at)
document_pages=ra
document_parts=ra
document_requests=ra
documents=ra+w(checked_at,page_count,pdf_sha256,rejection_reason,status,uploaded_at)
extractions=ra
hospitals=r
idempotency_keys=rad
input_changes=ra
ledger_entries=ra
line_classifications=ra
line_items=ra
members=r
model_calls=ra+w(attempts,cache_read_tokens,cache_write_tokens,cost_usd_micros,error_code,finished_at,input_tokens,latency_ms,output_tokens,response_object_key,status)
outbox=rad+w(attempts,last_error,next_attempt_at,published_at)
policies=r
policy_periods=r
review_decisions=ra
review_tasks=ra+w(assignee,decided_at,lease_expires_at,outcome,status)
schema_migrations='

# Everything claims_dashboard has any privilege on, in any schema of ours.
EXPECTED_DASHBOARD_GRANTS='reporting.claims_by_status=r
reporting.failed_and_stuck_claims=r
reporting.in_review_without_task=r
reporting.overdue_document_requests=r
reporting.review_tasks_past_target=r'

# What the reporting views show. A new column is a change here, in review: none may hold a
# name, an amount or document text.
EXPECTED_REPORTING_COLUMNS='claims_by_status(status,claims)
failed_and_stuck_claims(claim_id,status,problem,reason_code,since,age_seconds,alerting)
in_review_without_task(claim_id,claim_status,last_outcome,since,age_seconds)
overdue_document_requests(claim_id,status,requested_types,due_at,age_seconds)
review_tasks_past_target(claim_id,task_id,claim_status,task_status,reason_codes,submitted_at,age_seconds)'

failures=0
pass() { printf 'ok    %s\n' "$1"; }
fail() { printf 'FAIL  %s\n' "$1"; failures=$((failures + 1)); }

# query URL SQL: prints the result rows, unaligned and without headers.
query() { psql "$1" -X -q -A -t -v ON_ERROR_STOP=1 -c "$2" </dev/null; }

# must_pass NAME URL SQL: the SQL must succeed.
must_pass() {
	if out=$(psql "$2" -X -q -v ON_ERROR_STOP=1 -c "BEGIN; $3; ROLLBACK;" </dev/null 2>&1); then
		pass "$1"
	else
		fail "$1: $(printf '%s\n' "$out" | head -n 1)"
	fi
}

# must_fail NAME URL SQLSTATE SQL: the SQL must fail with exactly this SQLSTATE.
must_fail() {
	if out=$(psql "$2" -X -q -v ON_ERROR_STOP=1 -v VERBOSITY=verbose \
		-c "BEGIN; $4; ROLLBACK;" </dev/null 2>&1); then
		fail "$1: it succeeded"
	elif printf '%s\n' "$out" | grep -q "ERROR:  $3:"; then
		pass "$1"
	else
		fail "$1: expected SQLSTATE $3, got: $(printf '%s\n' "$out" | grep -m 1 'ERROR' || true)"
	fi
}

new_claim() { # new_claim [AMOUNT_PAISE]
	printf "INSERT INTO claims (id, member_id, admitted_on, discharged_on, hospital_name,
		claimed_amount_paise, workflow_id, created_by)
		VALUES ('%s', '%s', DATE '2026-05-01', DATE '2026-05-04', 'Synthetic General Hospital',
		%s, 'claim-%s', 'db-check')" "$CLAIM" "$SEED_MEMBER" "${1:-1250000}" "$CLAIM"
}

event() { # event SEQ PREV_HASH HASH
	printf "INSERT INTO audit_events (claim_id, seq, actor_type, actor_id, action, prev_hash, hash)
		VALUES ('%s', %s, 'service', 'db-check', 'claim.checked', %s, %s)" "$CLAIM" "$1" "$2" "$3"
}

document() { # document ID FILE_CONTENT
	printf "INSERT INTO documents (id, claim_id, file_name, content_type, size_bytes, sha256, object_key)
		VALUES ('%s', '%s', 'bill.pdf', 'application/pdf', 1024, sha256('%s'), 'claims/%s/%s')" \
		"$1" "$CLAIM" "$2" "$CLAIM" "$1"
}

uploaded() { # uploaded ID: complete found the object as declared
	printf "UPDATE documents SET status = 'uploaded', uploaded_at = now() WHERE id = '%s'" "$1"
}

outbox() { # outbox PAYLOAD
	printf "INSERT INTO outbox (event_id, claim_id, kind, workflow_id, name, payload)
		VALUES (gen_random_uuid(), '%s', 'workflow_start', 'claim-%s', 'ClaimWorkflow', %s)" \
		"$CLAIM" "$CLAIM" "$1"
}

other_claim() { # a second claim, for the checks that cross claims
	printf "INSERT INTO claims (id, member_id, admitted_on, discharged_on, hospital_name,
		claimed_amount_paise, workflow_id, created_by)
		VALUES ('%s', '%s', DATE '2026-05-01', DATE '2026-05-04', 'Synthetic General Hospital',
		1250000, 'claim-%s', 'db-check')" "$CLAIM2" "$SEED_MEMBER" "$CLAIM2"
}

accepted() { # accepted ID FILE_CONTENT PAGES: a file of $CLAIM the worker accepted
	document "$1" "$2"
	printf "; "
	uploaded "$1"
	printf "; UPDATE documents SET status = 'accepted', checked_at = now(), page_count = %s,
		pdf_sha256 = sha256('pdf') WHERE id = '%s'" "$3" "$1"
}

# pages DOCUMENT_ID COUNT: pages 1 to COUNT of a file, each with its own fingerprint.
pages() {
	printf "INSERT INTO document_pages (document_id, page_number, fingerprint, has_text_layer, text, spans)
		SELECT '%s', n, encode(sha256(convert_to('page-' || n, 'UTF8')), 'hex'), true, 'text', '[]'
		FROM generate_series(1, %s) AS n" "$1" "$2"
}

# page DOCUMENT_ID NUMBER [REPEATS_DOCUMENT_ID_LITERAL REPEATS_NUMBER]: one page, which may
# repeat another. The repeated file is an SQL literal, such as "'$DOC2'", or NULL.
page() {
	printf "INSERT INTO document_pages (document_id, page_number, fingerprint, has_text_layer, text, spans,
		repeats_document_id, repeats_page_number)
		VALUES ('%s', %s, encode(sha256('page-%s'), 'hex'), true, 'text', '[]', %s, %s)" \
		"$1" "$2" "$2" "${3:-NULL}" "${4:-NULL}"
}

part() { # part ID DOCUMENT_ID FIRST_PAGE LAST_PAGE TYPE
	printf "INSERT INTO document_parts (id, document_id, type, first_page, last_page)
		VALUES ('%s', '%s', '%s', %s, %s)" "$1" "$2" "$5" "$3" "$4"
}

model_call() { # model_call ID CLAIM_ID
	printf "INSERT INTO model_calls (id, claim_id, step, request_hash, provider, model, prompt_hash)
		VALUES ('%s', '%s', 'extraction.check', sha256('%s'), 'gemini', 'test-model', sha256('prompt'))" \
		"$1" "$2" "$1"
}

extraction() { # extraction ID CLAIM_ID DOCUMENT_ID JOB REQUEST MODEL_CALL_ID FIRST_PAGE LAST_PAGE
	printf "INSERT INTO extractions (id, claim_id, document_id, job, schema_version, request_hash,
		model_call_id, first_page, last_page, output, checks)
		VALUES ('%s', '%s', '%s', '%s', 'test.v1', sha256('%s'), '%s', %s, %s, '{}', '{}')" \
		"$1" "$2" "$3" "$4" "$5" "$6" "$7" "$8"
}

hospital() { # hospital REGISTRATION DIFFERENTIAL_BILLING
	printf "INSERT INTO hospitals (id, registration, name, differential_billing)
		VALUES (gen_random_uuid(), '%s', 'Synthetic General Hospital', '%s')" "$1" "$2"
}

# The adjudication tables' rows, all for $CLAIM.
claim_draft() { # claim_draft: the claim's stored draft header
	printf "INSERT INTO claim_drafts (claim_id, header, lines_sha256, line_count)
		VALUES ('%s', '{}', sha256('lines'), 2)" "$CLAIM"
}

line_item() { # line_item ID LABEL DOCUMENT_ID PAGE [AMOUNT_PAISE]
	printf "INSERT INTO line_items (id, claim_id, label, document_id, page_number, bill_type,
		description, quantity, unit_price_paise, amount_paise, candidates)
		VALUES ('%s', '%s', '%s', '%s', %s, 'hospital_bill', 'Room rent', 1, 100000, %s, '{}')" \
		"$1" "$CLAIM" "$2" "$3" "$4" "${5:-100000}"
}

classification() { # classification ID MODEL_CALL_ID REQUEST [SOURCE] [VALIDITY]
	printf "INSERT INTO line_classifications (id, claim_id, source, schema_version, request_hash,
		model_call_id, output, checks, validity)
		VALUES ('%s', '%s', '%s', 'line_classifier.v1', sha256('%s'), '%s', '{}', '{}', '%s')" \
		"$1" "$CLAIM" "${4:-single}" "$3" "$2" "${5:-valid}"
}

adjudication() { # adjudication ID VERSION [BILLED PAYABLE]
	printf "INSERT INTO adjudications (id, claim_id, version, rule_pack, engine_version,
		line_classification_id, claimed_paise, billed_paise, payable_paise, flags)
		VALUES ('%s', '%s', %s, 'arogya-sanjeevani/godigit-2024@1', '0.1.0', '%s', 200000, %s, %s, '[]')" \
		"$1" "$CLAIM" "$2" "$CLS1" "${3:-200000}" "${4:-150000}"
}

adjudication_line() { # adjudication_line LINE_ID CATEGORY TREATMENT_LITERAL EYE_LITERAL [BILLED PAYABLE]
	printf "INSERT INTO adjudication_lines (adjudication_id, claim_id, line_item_id, category, treatment,
		eye, confidence, billed_paise, payable_paise)
		VALUES ('%s', '%s', '%s', '%s', %s, %s, 90, %s, %s)" \
		"$ADJ1" "$CLAIM" "$1" "$2" "$3" "$4" "${5:-100000}" "${6:-100000}"
}

adjustment() { # adjustment SEQ DEDUCTED_PAISE
	printf "INSERT INTO adjustments (id, adjudication_id, claim_id, seq, line_item_id, rule_id, clause_id,
		deducted_paise, inputs, explanation)
		VALUES (gen_random_uuid(), '%s', '%s', %s, '%s', 'room-rent-daily-cap', 'C.I.1', %s, '[]',
		'Room rent above the daily cap.')" "$ADJ1" "$CLAIM" "$1" "$LINE1" "$2"
}

review_task() { # review_task ID [STATUS] [ADJUDICATION_LITERAL]
	printf "INSERT INTO review_tasks (id, claim_id, adjudication_id, reason_codes, status)
		VALUES ('%s', '%s', %s, '{high_value}', '%s')" "$1" "$CLAIM" "${3:-NULL}" "${2:-open}"
}

# adjudicated: $CLAIM with a stored draft of two lines, a valid classification and version 1.
adjudicated() {
	printf "%s; %s; %s; %s; %s; %s; %s; %s; %s" "$(new_claim)" "$(accepted "$DOC1" file-a 2)" "$(pages "$DOC1" 2)" \
		"$(claim_draft)" "$(line_item "$LINE1" B1-L001 "$DOC1" 1)" "$(line_item "$LINE2" B1-L002 "$DOC1" 2)" \
		"$(model_call "$MODEL1" "$CLAIM")" "$(classification "$CLS1" "$MODEL1" req-1)" "$(adjudication "$ADJ1" 1)"
}

# The review decision's rows (migration 000006).
decision() { # decision ID TASK_ID OUTCOME ADJUDICATION_LITERAL [CLAIM_ID]
	printf "INSERT INTO review_decisions (id, claim_id, task_id, adjudication_id, reviewer, outcome,
		reason_codes, claim_version)
		VALUES ('%s', '%s', '%s', %s, 'reviewer-1', '%s', '{verified}', 1)" "$1" "${5:-$CLAIM}" "$2" "$4" "$3"
}

input_change() { # input_change DECISION_ID SEQ LINE_LITERAL FIELD VALUE
	printf "INSERT INTO input_changes (decision_id, claim_id, seq, line_item_id, field, model_value, value)
		VALUES ('%s', '%s', %s, %s, '%s', NULL, '%s')" "$1" "$CLAIM" "$2" "$3" "$4" "$5"
}

# The ledger's rows (migration 000007).
ledger_entry() { # ledger_entry SOURCE CLAIM_LITERAL ADJUDICATION_LITERAL KIND AMOUNT_PAISE [MEMBER_ID]
	printf "INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, claim_id,
		adjudication_id, kind, amount_paise)
		VALUES (gen_random_uuid(), '%s', '%s', '%s', '%s', %s, %s, '%s', %s)" \
		"$SEED_POLICY" "$SEED_PERIOD" "${6:-$SEED_MEMBER}" "$1" "$2" "$3" "$4" "$5"
}

# reviewed: $CLAIM adjudicated, with its task on version 1.
reviewed() {
	printf "%s; %s" "$(adjudicated)" "$(review_task "$TASK1" open "'$ADJ1'")"
}

# The agent loop's rows (migration 000005).
agent_run() { # agent_run ID CLAIM_ID
	printf "INSERT INTO agent_runs (id, claim_id, model, prompt_version, tools_version, max_turns, token_budget)
		VALUES ('%s', '%s', 'test-model', 'v1', 'v1', 12, 0)" "$1" "$2"
}

agent_message() { # agent_message RUN_ID TURN ROLE CALL_INDEX MODEL_CALL_LITERAL CONTENT [TOKENS_LITERAL]
	printf "INSERT INTO agent_messages (run_id, claim_id, turn, role, call_index, model_call_id, content, input_tokens)
		VALUES ('%s', '%s', %s, '%s', %s, %s, '%s', %s)" "$1" "$CLAIM" "$2" "$3" "$4" "$5" "$6" "${7:-NULL}"
}

loop_classification() { # loop_classification ID MODEL_CALL_ID RUN_LITERAL [SOURCE]
	printf "INSERT INTO line_classifications (id, claim_id, source, schema_version, request_hash,
		model_call_id, output, checks, validity, agent_run_id)
		VALUES ('%s', '%s', '%s', 'line_classifier.v1', sha256('loop'), '%s', '{}', '{}', 'valid', %s)" 		"$1" "$CLAIM" "${4:-loop}" "$2" "$3"
}

# looped: $CLAIM with a run, its first model turn and that turn's one result.
looped() {
	printf "%s; %s; %s; %s; %s" "$(new_claim)" "$(model_call "$MODEL1" "$CLAIM")" "$(agent_run "$RUN1" "$CLAIM")" 		"$(agent_message "$RUN1" 1 model 0 "'$MODEL1'" '[]' 9000)" "$(agent_message "$RUN1" 1 tool 0 NULL '{}')"
}

idempotency_key() { # idempotency_key REQUEST
	printf "INSERT INTO idempotency_keys (principal, idempotency_key, request_hash,
		response_status, response_body, expires_at)
		VALUES ('db-check', 'key-1', sha256('%s'), 201, '{}', now() + interval '1 day')" "$1"
}

# Preconditions: both roles can connect, and the seed is loaded.
query "$OWNER_URL" 'SELECT 1' >/dev/null || { echo "cannot connect as claims_owner" >&2; exit 2; }
query "$APP_URL" 'SELECT 1' >/dev/null || { echo "cannot connect as claims_app" >&2; exit 2; }
query "$DASHBOARD_URL" 'SELECT 1' >/dev/null || { echo "cannot connect as claims_dashboard: run go run ./cmd/dev up" >&2; exit 2; }
if [ "$(query "$OWNER_URL" "SELECT count(*) FROM members WHERE id = '$SEED_MEMBER'")" != 1 ]; then
	echo "the seed data is missing: run go run ./cmd/dev seed first" >&2
	exit 2
fi

echo "privileges"
actual=$(query "$OWNER_URL" "
	SELECT c.relname || '=' || concat(
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'SELECT') THEN 'r' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'INSERT') THEN 'a' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'UPDATE') THEN 'w' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'DELETE') THEN 'd' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'TRUNCATE') THEN 'D' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'REFERENCES') THEN 'x' END,
	         CASE WHEN has_table_privilege('claims_app', c.oid, 'TRIGGER') THEN 't' END)
	       || coalesce((
	         SELECT '+w(' || string_agg(a.attname, ',' ORDER BY a.attname) || ')'
	         FROM pg_attribute a
	         WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
	           AND NOT has_table_privilege('claims_app', c.oid, 'UPDATE')
	           AND has_column_privilege('claims_app', c.oid, a.attnum, 'UPDATE')), '')
	FROM pg_class c
	JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
	ORDER BY c.relname")
if [ "$actual" = "$EXPECTED_GRANTS" ]; then
	pass "claims_app has exactly the expected privileges"
else
	fail "claims_app's privileges differ from the list in this script"
	printf '      expected:\n%s\n      actual:\n%s\n' "$EXPECTED_GRANTS" "$actual"
fi
must_fail "claims_app cannot create tables" "$APP_URL" 42501 "CREATE TABLE db_check_probe (id int)"
must_fail "claims_app cannot change policies" "$APP_URL" 42501 "UPDATE policies SET wording_uin = wording_uin"
must_fail "claims_app cannot delete claims" "$APP_URL" 42501 "DELETE FROM claims"
must_fail "claims_app cannot change who created a claim" "$APP_URL" 42501 \
	"UPDATE claims SET created_by = 'someone-else'"
if [ "$(query "$APP_URL" 'SHOW statement_timeout')" = 10s ]; then
	pass "claims_app sessions have a statement timeout"
else
	fail "claims_app sessions have no 10s statement timeout"
fi

echo "reporting and claims_dashboard"
actual=$(query "$OWNER_URL" "
	SELECT n.nspname || '.' || c.relname || '=' || concat(
	         CASE WHEN has_any_column_privilege('claims_dashboard', c.oid, 'SELECT') THEN 'r' END,
	         CASE WHEN has_any_column_privilege('claims_dashboard', c.oid, 'INSERT') THEN 'a' END,
	         CASE WHEN has_any_column_privilege('claims_dashboard', c.oid, 'UPDATE') THEN 'w' END,
	         CASE WHEN has_table_privilege('claims_dashboard', c.oid, 'DELETE') THEN 'd' END,
	         CASE WHEN has_table_privilege('claims_dashboard', c.oid, 'TRUNCATE') THEN 'D' END,
	         CASE WHEN has_any_column_privilege('claims_dashboard', c.oid, 'REFERENCES') THEN 'x' END,
	         CASE WHEN has_table_privilege('claims_dashboard', c.oid, 'TRIGGER') THEN 't' END)
	FROM pg_class c
	JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname <> 'information_schema' AND NOT starts_with(n.nspname, 'pg_')
	  AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
	  AND (has_any_column_privilege('claims_dashboard', c.oid, 'SELECT, INSERT, UPDATE, REFERENCES')
	    OR has_table_privilege('claims_dashboard', c.oid, 'DELETE, TRUNCATE, TRIGGER'))
	ORDER BY n.nspname, c.relname")
if [ "$actual" = "$EXPECTED_DASHBOARD_GRANTS" ]; then
	pass "claims_dashboard has exactly the reporting views"
else
	fail "claims_dashboard's privileges differ from the list in this script"
	printf '      expected:\n%s\n      actual:\n%s\n' "$EXPECTED_DASHBOARD_GRANTS" "$actual"
fi
actual=$(query "$OWNER_URL" "
	SELECT c.relname || '(' || string_agg(a.attname, ',' ORDER BY a.attnum) || ')'
	FROM pg_class c
	JOIN pg_namespace n ON n.oid = c.relnamespace
	JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
	WHERE n.nspname = 'reporting'
	GROUP BY c.relname
	ORDER BY c.relname")
if [ "$actual" = "$EXPECTED_REPORTING_COLUMNS" ]; then
	pass "the reporting views show only the expected columns"
else
	fail "the reporting views' columns differ from the list in this script"
	printf '      expected:\n%s\n      actual:\n%s\n' "$EXPECTED_REPORTING_COLUMNS" "$actual"
fi
if [ "$(query "$OWNER_URL" "
	SELECT count(*) FROM pg_roles r
	WHERE r.rolname = 'claims_dashboard'
	  AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
	  AND NOT EXISTS (SELECT FROM pg_auth_members m WHERE m.member = r.oid)")" = 1 ]; then
	pass "claims_dashboard has no special attributes and belongs to no role"
else
	fail "claims_dashboard has a special attribute or belongs to a role"
fi
if [ "$(query "$DASHBOARD_URL" 'SHOW default_transaction_read_only')" = on ]; then
	pass "claims_dashboard sessions are read-only by default"
else
	fail "claims_dashboard sessions are not read-only by default"
fi
for v in claims_by_status failed_and_stuck_claims in_review_without_task overdue_document_requests review_tasks_past_target; do
	must_pass "claims_dashboard can read reporting.$v" "$DASHBOARD_URL" "SELECT count(*) FROM reporting.$v"
done
for t in claims members audit_events documents line_items outbox; do
	must_fail "claims_dashboard cannot read $t" "$DASHBOARD_URL" 42501 "SELECT 1 FROM $t"
done
# In a read-write transaction, so it is the grants that refuse and not the read-only default.
must_fail "claims_dashboard cannot write a claim" "$DASHBOARD_URL" 42501 \
	"SET TRANSACTION READ WRITE; UPDATE claims SET status = status"
must_fail "claims_dashboard cannot create a table" "$DASHBOARD_URL" 42501 \
	"SET TRANSACTION READ WRITE; CREATE TABLE reporting.db_check_probe (id int)"
must_fail "claims_app cannot read the reporting views" "$APP_URL" 42501 "SELECT 1 FROM reporting.claims_by_status"

echo "audit chain"
E1=$(event 1 NULL "sha256('e1')")
E2=$(event 2 "sha256('e1')" "sha256('e2')")
must_pass "an app can append linked events" "$APP_URL" "$(new_claim); $E1; $E2"
must_fail "the first event has no previous hash" "$APP_URL" 23514 \
	"$(new_claim); $(event 1 "sha256('e0')" "sha256('e1')")"
must_fail "a wrong previous hash is rejected" "$APP_URL" 23503 \
	"$(new_claim); $E1; $(event 2 "sha256('forged')" "sha256('e2')")"
must_fail "a gap in the chain is rejected" "$APP_URL" 23503 \
	"$(new_claim); $E1; $(event 3 "sha256('e1')" "sha256('e3')")"
must_fail "a fork in the chain is rejected" "$APP_URL" 23505 \
	"$(new_claim); $E1; $E2; $(event 2 "sha256('e1')" "sha256('e2-fork')")"
must_fail "claims_app cannot UPDATE audit events" "$APP_URL" 42501 "UPDATE audit_events SET actor_id = actor_id"
must_fail "claims_app cannot DELETE audit events" "$APP_URL" 42501 "DELETE FROM audit_events"
must_fail "claims_app cannot TRUNCATE audit events" "$APP_URL" 42501 "TRUNCATE audit_events"
must_fail "the owner cannot UPDATE audit events either" "$OWNER_URL" 42501 "UPDATE audit_events SET actor_id = actor_id"
must_fail "the owner cannot DELETE audit events either" "$OWNER_URL" 42501 "DELETE FROM audit_events"
must_fail "the owner cannot TRUNCATE audit events either" "$OWNER_URL" 42501 "TRUNCATE audit_events"

echo "claims"
must_fail "a claimed amount must be positive" "$APP_URL" 23514 "$(new_claim 0)"
must_fail "a submitted claim needs its submission time" "$APP_URL" 23514 \
	"$(new_claim); UPDATE claims SET status = 'submitted' WHERE id = '$CLAIM'"
must_fail "a decided claim needs its decision time" "$APP_URL" 23514 \
	"$(new_claim); UPDATE claims SET status = 'decided', submitted_at = now() WHERE id = '$CLAIM'"
must_pass "every update bumps the claim's version" "$APP_URL" \
	"$(new_claim); UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = '$CLAIM';
	 DO \$\$ BEGIN
	   IF (SELECT version FROM claims WHERE id = '$CLAIM') <> 2 THEN
	     RAISE EXCEPTION 'version was not bumped';
	   END IF;
	 END \$\$"
must_fail "an idempotency key is single-use per caller" "$APP_URL" 23505 \
	"$(idempotency_key first); $(idempotency_key second)"

echo "policies"
must_fail "policy years cannot overlap" "$OWNER_URL" 23P01 \
	"INSERT INTO policy_periods (id, policy_id, starts_on, ends_on, sum_insured_paise)
	 VALUES (gen_random_uuid(), '$SEED_POLICY', DATE '2026-10-01', DATE '2027-09-30', 50000000)"
must_pass "the next policy year can follow the current one" "$OWNER_URL" \
	"INSERT INTO policy_periods (id, policy_id, starts_on, ends_on, sum_insured_paise)
	 VALUES (gen_random_uuid(), '$SEED_POLICY', DATE '2027-04-01', DATE '2028-03-31', 50000000)"

echo "documents and outbox"
must_fail "the same file cannot be attached to a claim twice" "$APP_URL" 23505 \
	"$(new_claim); $(document "$DOC1" file-a); $(document "$DOC2" file-a)"
must_pass "a rejected upload can be retried" "$APP_URL" \
	"$(new_claim); $(document "$DOC1" file-a);
	 UPDATE documents SET status = 'rejected', rejection_reason = 'checksum_mismatch' WHERE id = '$DOC1';
	 $(document "$DOC2" file-a)"
must_fail "an uploaded document needs its upload time" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a); UPDATE documents SET status = 'uploaded' WHERE id = '$DOC1'"
must_pass "a checked document is accepted with its page count and PDF hash" "$APP_URL" \
	"$(new_claim); $(document "$DOC1" file-a); $(uploaded "$DOC1");
	 UPDATE documents SET status = 'accepted', checked_at = now(), page_count = 3,
	        pdf_sha256 = sha256('pdf') WHERE id = '$DOC1'"
must_fail "an accepted document needs its PDF hash" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a); $(uploaded "$DOC1");
	 UPDATE documents SET status = 'accepted', checked_at = now(), page_count = 3 WHERE id = '$DOC1'"
must_fail "an accepted document needs its check time" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a); $(uploaded "$DOC1");
	 UPDATE documents SET status = 'accepted', page_count = 3, pdf_sha256 = sha256('pdf') WHERE id = '$DOC1'"
must_fail "a file rejected by the worker needs its check time" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a); $(uploaded "$DOC1");
	 UPDATE documents SET status = 'rejected', rejection_reason = 'encrypted' WHERE id = '$DOC1'"
must_fail "a document can't be accepted before it is uploaded" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a);
	 UPDATE documents SET status = 'accepted', uploaded_at = now(), checked_at = now(),
	        page_count = 3, pdf_sha256 = sha256('pdf') WHERE id = '$DOC1'"
must_fail "a rejected document stays rejected" "$APP_URL" 23514 \
	"$(new_claim); $(document "$DOC1" file-a);
	 UPDATE documents SET status = 'rejected', rejection_reason = 'missing_object' WHERE id = '$DOC1';
	 UPDATE documents SET status = 'uploaded', rejection_reason = NULL, uploaded_at = now() WHERE id = '$DOC1'"
must_pass "claims_app can queue a workflow message" "$APP_URL" \
	"$(new_claim); $(outbox "jsonb_build_object('claimId', '$CLAIM')")"
must_fail "outbox payloads carry IDs, not documents" "$APP_URL" 23514 \
	"$(new_claim); $(outbox "jsonb_build_object('text', repeat('x', 4096))")"

echo "extraction results"
must_pass "an accepted file's pages, parts and answers are stored" "$APP_URL" \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(part "$PART1" "$DOC1" 1 3 hospital_bill);
	 $(model_call "$MODEL1" "$CLAIM"); $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 3)"
must_fail "a page number is stored once per file" "$APP_URL" 23505 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(page "$DOC1" 1); $(page "$DOC1" 1)"
must_pass "a page can repeat an earlier page of another file" "$APP_URL" \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(accepted "$DOC2" file-b 3);
	 $(page "$DOC1" 1); $(page "$DOC2" 1 "'$DOC1'" 1)"
must_fail "a repeated page must exist" "$APP_URL" 23503 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(accepted "$DOC2" file-b 3); $(page "$DOC2" 1 "'$DOC1'" 1)"
must_fail "a page can't repeat a later page of its own file" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(page "$DOC1" 2); $(page "$DOC1" 1 "'$DOC1'" 2)"
must_fail "a repeat names a file and a page, or neither" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(page "$DOC1" 1); $(page "$DOC1" 2 "'$DOC1'" NULL)"
must_fail "a page's fingerprint is a SHA-256 in hex" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3);
	 INSERT INTO document_pages (document_id, page_number, fingerprint, has_text_layer, text, spans)
	 VALUES ('$DOC1', 1, 'not-a-hash', true, 'text', '[]')"
must_pass "parts can sit side by side in one file" "$APP_URL" \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(part "$PART1" "$DOC1" 1 1 claim_form); $(part "$PART2" "$DOC1" 2 3 hospital_bill)"
must_fail "parts in one file can't overlap" "$APP_URL" 23P01 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(part "$PART1" "$DOC1" 1 2 claim_form); $(part "$PART2" "$DOC1" 2 3 hospital_bill)"
must_fail "a part's pages must exist in its file" "$APP_URL" 23503 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(part "$PART1" "$DOC1" 2 4 hospital_bill)"
must_fail "a part's last page can't come before its first" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(part "$PART1" "$DOC1" 3 2 hospital_bill)"
must_fail "a part's type is one of the page types" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(part "$PART1" "$DOC1" 1 3 hospital-bill)"
must_fail "an answer is stored once per claim, job and request" "$APP_URL" 23505 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(model_call "$MODEL1" "$CLAIM"); $(model_call "$MODEL2" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 3);
	 $(extraction "$EXT2" "$CLAIM" "$DOC1" line_items req-1 "$MODEL2" 1 3)"
must_pass "a re-ask is another request and adds a row" "$APP_URL" \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(model_call "$MODEL1" "$CLAIM"); $(model_call "$MODEL2" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 3);
	 $(extraction "$EXT2" "$CLAIM" "$DOC1" line_items req-2 "$MODEL2" 1 3)"
must_fail "a model call answers once" "$APP_URL" 23505 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(model_call "$MODEL1" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 3);
	 $(extraction "$EXT2" "$CLAIM" "$DOC1" line_items req-2 "$MODEL1" 1 3)"
must_fail "an answer can't use another claim's model call" "$APP_URL" 23503 \
	"$(new_claim); $(other_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(model_call "$MODEL1" "$CLAIM2");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 3)"
must_fail "an answer can't name another claim's file" "$APP_URL" 23503 \
	"$(new_claim); $(other_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3);
	 $(model_call "$MODEL1" "$CLAIM2");
	 $(extraction "$EXT1" "$CLAIM2" "$DOC1" line_items req-1 "$MODEL1" 1 3)"
must_fail "an answer's pages must exist in its file" "$APP_URL" 23503 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(model_call "$MODEL1" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" line_items req-1 "$MODEL1" 1 4)"
must_fail "a page classification reads one page" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(model_call "$MODEL1" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" page_classification req-1 "$MODEL1" 1 2)"
must_fail "an answer's job is a known job" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 3); $(pages "$DOC1" 3); $(model_call "$MODEL1" "$CLAIM");
	 $(extraction "$EXT1" "$CLAIM" "$DOC1" made_up_job req-1 "$MODEL1" 1 3)"
for t in document_pages document_parts extractions; do
	must_fail "claims_app cannot UPDATE $t" "$APP_URL" 42501 "UPDATE $t SET created_at = created_at"
	must_fail "claims_app cannot DELETE from $t" "$APP_URL" 42501 "DELETE FROM $t"
done

echo "hospitals"
must_pass "the owner can register a hospital" "$OWNER_URL" "$(hospital SYN-HR-CHECK-1 yes)"
must_fail "a registration number is registered once" "$OWNER_URL" 23505 \
	"$(hospital SYN-HR-CHECK-1 yes); $(hospital SYN-HR-CHECK-1 no)"
must_fail "differential billing is yes, no or unknown" "$OWNER_URL" 23514 "$(hospital SYN-HR-CHECK-1 maybe)"
must_fail "claims_app cannot add a hospital" "$APP_URL" 42501 "$(hospital SYN-HR-CHECK-1 yes)"
must_fail "claims_app cannot change a hospital" "$APP_URL" 42501 "UPDATE hospitals SET differential_billing = 'yes'"
must_fail "claims_app cannot delete a hospital" "$APP_URL" 42501 "DELETE FROM hospitals"

echo "adjudication and review"
must_pass "a draft, its lines, a classification, an adjudication, its lines, adjustments and a task are stored" "$APP_URL" \
	"$(adjudicated); $(adjudication_line "$LINE1" room-rent NULL NULL 100000 50000);
	 $(adjudication_line "$LINE2" other-hospital-charges NULL NULL); $(adjustment 1 50000);
	 $(review_task "$TASK1" open "'$ADJ1'")"
must_fail "a claim's draft is stored once" "$APP_URL" 23505 \
	"$(new_claim); $(claim_draft); $(claim_draft)"
must_fail "a line needs its claim's stored draft" "$APP_URL" 23503 \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(line_item "$LINE1" B1-L001 "$DOC1" 1)"
must_fail "a line label is stored once per claim" "$APP_URL" 23505 \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(claim_draft);
	 $(line_item "$LINE1" B1-L001 "$DOC1" 1); $(line_item "$LINE2" B1-L001 "$DOC1" 2)"
must_fail "a line label is bill and line" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(claim_draft); $(line_item "$LINE1" L001 "$DOC1" 1)"
must_fail "a line's page must exist in its file" "$APP_URL" 23503 \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(claim_draft); $(line_item "$LINE1" B1-L001 "$DOC1" 3)"
must_fail "a line's amount is at least zero" "$APP_URL" 23514 \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(claim_draft); $(line_item "$LINE1" B1-L001 "$DOC1" 1 -1)"
must_pass "a line with no printed amount is stored, flagged" "$APP_URL" \
	"$(new_claim); $(accepted "$DOC1" file-a 2); $(pages "$DOC1" 2); $(claim_draft);
	 INSERT INTO line_items (id, claim_id, label, document_id, page_number, bill_type, description, candidates, flags)
	 VALUES ('$LINE1', '$CLAIM', 'B1-L001', '$DOC1', 1, 'hospital_bill', 'Room rent', '{}', '{line_value_missing}')"
must_fail "a classification is stored once per claim, source and request" "$APP_URL" 23505 \
	"$(new_claim); $(model_call "$MODEL1" "$CLAIM"); $(model_call "$MODEL2" "$CLAIM");
	 $(classification "$CLS1" "$MODEL1" req-1); $(classification "$ADJ2" "$MODEL2" req-1)"
must_pass "an invalid classification is stored" "$APP_URL" \
	"$(new_claim); $(model_call "$MODEL1" "$CLAIM"); $(classification "$CLS1" "$MODEL1" req-1 single invalid)"
must_fail "a classification's source is single or loop" "$APP_URL" 23514 \
	"$(new_claim); $(model_call "$MODEL1" "$CLAIM"); $(classification "$CLS1" "$MODEL1" req-1 agent)"
must_fail "a classification can't use another claim's model call" "$APP_URL" 23503 \
	"$(new_claim); $(other_claim); $(model_call "$MODEL1" "$CLAIM2"); $(classification "$CLS1" "$MODEL1" req-1)"
must_fail "an adjudication version is stored once per claim" "$APP_URL" 23505 \
	"$(adjudicated); $(adjudication "$ADJ2" 1)"
must_pass "a recompute is a new version" "$APP_URL" "$(adjudicated); $(adjudication "$ADJ2" 2)"
must_fail "an adjudication never pays more than was billed" "$APP_URL" 23514 \
	"$(adjudicated); $(adjudication "$ADJ2" 2 100000 100001)"
must_pass "an adjudication may pay more than was claimed" "$APP_URL" \
	"$(adjudicated); $(adjudication "$ADJ2" 2 900000 800000)"
must_fail "an adjudication line never pays more than was billed" "$APP_URL" 23514 \
	"$(adjudicated); $(adjudication_line "$LINE1" room-rent NULL NULL 100000 100001)"
must_fail "an adjudication line's category is the engine's" "$APP_URL" 23514 \
	"$(adjudicated); $(adjudication_line "$LINE1" room_rent NULL NULL)"
must_fail "an eye is named only for a cataract" "$APP_URL" 23514 \
	"$(adjudicated); $(adjudication_line "$LINE1" other-hospital-charges NULL "'left'")"
must_pass "a cataract line names its eye" "$APP_URL" \
	"$(adjudicated); $(adjudication_line "$LINE1" other-hospital-charges "'cataract'" "'left'")"
must_fail "an adjustment deducts more than zero" "$APP_URL" 23514 "$(adjudicated); $(adjustment 1 0)"
must_fail "adjustments are numbered once per adjudication" "$APP_URL" 23505 \
	"$(adjudicated); $(adjustment 1 100); $(adjustment 1 200)"
must_pass "a task can have no adjudication (the engine couldn't run)" "$APP_URL" \
	"$(new_claim); $(review_task "$TASK1")"
must_fail "a claim has one open task" "$APP_URL" 23505 \
	"$(new_claim); $(review_task "$TASK1"); $(review_task "$TASK2")"
must_fail "a decided task has its outcome" "$APP_URL" 23514 "$(new_claim); $(review_task "$TASK1" decided)"
must_fail "a task can't name another claim's adjudication" "$APP_URL" 23503 \
	"$(adjudicated); $(other_claim);
	 INSERT INTO review_tasks (id, claim_id, adjudication_id) VALUES ('$TASK1', '$CLAIM2', '$ADJ1')"
must_pass "a run stores its turns and results" "$APP_URL" "$(looped)"
must_fail "a claim runs the loop once" "$APP_URL" 23505 "$(looped); $(agent_run "$RUN2" "$CLAIM")"
must_fail "a turn's message is stored once" "$APP_URL" 23505 	"$(looped); $(model_call "$MODEL2" "$CLAIM"); $(agent_message "$RUN1" 1 model 0 "'$MODEL2'" '[]' 9000)"
must_fail "a model message names its model call" "$APP_URL" 23514 	"$(looped); $(agent_message "$RUN1" 2 model 0 NULL '[]' 9000)"
must_fail "a tool message names no model call" "$APP_URL" 23514 	"$(looped); $(model_call "$MODEL2" "$CLAIM"); $(agent_message "$RUN1" 1 tool 1 "'$MODEL2'" '{}')"
must_fail "a model message is a list of calls" "$APP_URL" 23514 	"$(looped); $(model_call "$MODEL2" "$CLAIM"); $(agent_message "$RUN1" 2 model 0 "'$MODEL2'" '{}' 9000)"
must_fail "a model call makes one turn" "$APP_URL" 23505 	"$(looped); $(agent_message "$RUN1" 2 model 0 "'$MODEL1'" '[]' 9000)"
must_fail "a message can't use another claim's model call" "$APP_URL" 23503 	"$(looped); $(other_claim); $(model_call "$MODEL2" "$CLAIM2"); $(agent_message "$RUN1" 2 model 0 "'$MODEL2'" '[]' 9000)"
must_pass "a loop classification names its run" "$APP_URL" "$(looped); $(loop_classification "$CLS1" "$MODEL1" "'$RUN1'")"
must_fail "a loop classification can't name no run" "$APP_URL" 23514 	"$(looped); $(loop_classification "$CLS1" "$MODEL1" NULL)"
must_fail "a single call's classification names no run" "$APP_URL" 23514 	"$(looped); $(loop_classification "$CLS1" "$MODEL1" "'$RUN1'" single)"
must_fail "a classification can't name another claim's run" "$APP_URL" 23503 	"$(looped); $(other_claim); $(agent_run "$RUN2" "$CLAIM2"); $(loop_classification "$CLS1" "$MODEL1" "'$RUN2'")"
must_pass "a reviewer leases a task" "$APP_URL" \
	"$(reviewed); UPDATE review_tasks SET status = 'leased', assignee = 'reviewer-1',
	 lease_expires_at = now() + interval '30 minutes' WHERE id = '$TASK1'"
must_pass "a decided task has its outcome and time" "$APP_URL" \
	"$(reviewed); UPDATE review_tasks SET status = 'decided', outcome = 'approve', decided_at = now() WHERE id = '$TASK1'"
for c in id claim_id adjudication_id reason_codes created_at awaits_decision decision_id; do
	must_fail "claims_app cannot change a task's $c" "$APP_URL" 42501 "UPDATE review_tasks SET $c = $c"
done
must_pass "a decision is stored with its changes" "$APP_URL" \
	"$(reviewed); $(decision "$DEC1" "$TASK1" override "'$ADJ1'");
	 $(input_change "$DEC1" 1 "'$LINE1'" category diagnostics); $(input_change "$DEC1" 2 NULL accident true)"
must_fail "a task has one decision" "$APP_URL" 23505 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'"); $(decision "$DEC2" "$TASK1" correct "'$ADJ1'")"
must_fail "only an adjudication can be approved" "$APP_URL" 23514 \
	"$(new_claim); $(review_task "$TASK1"); $(decision "$DEC1" "$TASK1" approve NULL)"
must_fail "a decision can't name another claim's task" "$APP_URL" 23503 \
	"$(reviewed); $(other_claim); $(decision "$DEC1" "$TASK1" correct NULL "$CLAIM2")"
must_fail "a decision's outcome is approve, correct or override" "$APP_URL" 23514 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" deny "'$ADJ1'")"
must_fail "a change's field is from the closed list" "$APP_URL" 23514 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'"); $(input_change "$DEC1" 1 "'$LINE1'" payablePaise 0)"
must_fail "a line input names its line" "$APP_URL" 23514 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'"); $(input_change "$DEC1" 1 NULL amountPaise 100)"
must_fail "a claim-level input names no line" "$APP_URL" 23514 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" override "'$ADJ1'"); $(input_change "$DEC1" 1 "'$LINE1'" preExisting true)"
must_fail "a change can't name another claim's line" "$APP_URL" 23503 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'"); $(other_claim);
	 INSERT INTO input_changes (decision_id, claim_id, seq, line_item_id, field, value)
	 VALUES ('$DEC1', '$CLAIM2', 1, '$LINE1', 'amountPaise', '100')"
must_pass "a recompute's task names the decision that opened it" "$APP_URL" \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'");
	 UPDATE review_tasks SET status = 'decided', outcome = 'correct', decided_at = now() WHERE id = '$TASK1';
	 $(adjudication "$ADJ2" 2);
	 INSERT INTO review_tasks (id, claim_id, adjudication_id, awaits_decision, decision_id)
	 VALUES ('$TASK2', '$CLAIM', '$ADJ2', true, '$DEC1')"
must_fail "a decision opens one task" "$APP_URL" 23505 \
	"$(reviewed); $(decision "$DEC1" "$TASK1" correct "'$ADJ1'");
	 UPDATE review_tasks SET status = 'decided', outcome = 'correct', decided_at = now() WHERE id = '$TASK1';
	 INSERT INTO review_tasks (id, claim_id, decision_id) VALUES ('$TASK2', '$CLAIM', '$DEC1');
	 UPDATE review_tasks SET status = 'decided', outcome = 'correct', decided_at = now() WHERE id = '$TASK2';
	 INSERT INTO review_tasks (id, claim_id, decision_id) VALUES (gen_random_uuid(), '$CLAIM', '$DEC1')"
must_pass "a finalized claim writes its entries" "$APP_URL" \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" paid 150000);
	 $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" cataract_left 40000)"
must_pass "an opening entry names no claim" "$APP_URL" "$(ledger_entry opening NULL NULL paid 40000000)"
must_fail "a finalized claim writes each kind once" "$APP_URL" 23505 \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" paid 150000);
	 $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" paid 150000)"
must_fail "a ledger entry is above zero" "$APP_URL" 23514 \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" paid 0)"
must_fail "a ledger entry's kind is from the closed list" "$APP_URL" 23514 \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" bonus 100)"
must_fail "a finalize entry names its claim and version" "$APP_URL" 23514 \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" NULL paid 100)"
must_fail "an opening entry names no claim" "$APP_URL" 23514 \
	"$(adjudicated); $(ledger_entry opening "'$CLAIM'" "'$ADJ1'" paid 100)"
must_fail "an entry's claim is its member's" "$APP_URL" 23503 \
	"$(adjudicated); $(ledger_entry finalize "'$CLAIM'" "'$ADJ1'" paid 100 ffffffff-0000-7000-8000-0000000000ff)"
must_fail "an entry's year is its policy's" "$APP_URL" 23503 \
	"INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, kind, amount_paise)
	 VALUES (gen_random_uuid(), '$SEED_POLICY', '$CLAIM', '$SEED_MEMBER', 'opening', 'paid', 100)"

request() { # request [TYPES [WAIT_SECONDS [DUE_SECONDS]]]: one ask of the db-check claim
	both='{claim_form,kyc}'
	printf "INSERT INTO document_requests (id, claim_id, types, wait_seconds, created_at, due_at)
		VALUES (gen_random_uuid(), '%s', '%s', %s, TIMESTAMPTZ '2026-12-06 10:00:00+00',
		TIMESTAMPTZ '2026-12-06 10:00:00+00' + %s * interval '1 second')" "$CLAIM" "${1:-$both}" "${2:-60}" "${3:-${2:-60}}"
}
submitted() { printf "%s; UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = '%s'" "$(new_claim)" "$CLAIM"; }

echo "asking for documents"
must_pass "a claim's missing documents are asked for" "$APP_URL" "$(new_claim); $(request)"
must_fail "a claim is asked once" "$APP_URL" 23505 "$(new_claim); $(request); $(request)"
must_fail "a request names a type from the gating list" "$APP_URL" 23514 "$(new_claim); $(request '{claim_form,photo_id}')"
must_fail "a request names at least one type" "$APP_URL" 23514 "$(new_claim); $(request '{}')"
must_fail "a request's wait is above zero" "$APP_URL" 23514 "$(new_claim); $(request '{kyc}' 0 0)"
must_fail "a request's due time is its wait after the ask" "$APP_URL" 23514 "$(new_claim); $(request '{kyc}' 60 61)"
must_fail "a request belongs to a claim" "$APP_URL" 23503 	"INSERT INTO document_requests (id, claim_id, types, wait_seconds, created_at, due_at)
	 VALUES (gen_random_uuid(), gen_random_uuid(), '{kyc}', 60, now(), now() + 60 * interval '1 second')"
must_pass "a submitted claim's documents become complete once" "$APP_URL" 	"$(submitted); UPDATE claims SET documents_complete_at = now() WHERE id = '$CLAIM'"
must_fail "a claim's documents can't be complete before it is submitted" "$APP_URL" 23514 	"$(new_claim); UPDATE claims SET documents_complete_at = now() WHERE id = '$CLAIM'"
must_fail "the time a claim's documents became complete never changes" "$APP_URL" 23514 	"$(submitted); UPDATE claims SET documents_complete_at = now() WHERE id = '$CLAIM';
	 UPDATE claims SET documents_complete_at = now() + interval '1 day' WHERE id = '$CLAIM'"

for t in claim_drafts line_items line_classifications adjudications adjudication_lines adjustments review_tasks agent_runs agent_messages review_decisions input_changes ledger_entries document_requests; do
	must_fail "claims_app cannot UPDATE $t" "$APP_URL" 42501 "UPDATE $t SET created_at = created_at"
	must_fail "claims_app cannot DELETE from $t" "$APP_URL" 42501 "DELETE FROM $t"
done

if [ "$failures" -gt 0 ]; then
	printf '\n%s check(s) failed\n' "$failures"
	exit 1
fi
printf '\nall checks passed\n'
