-- The reporting views Grafana's dashboard and alerts read (ADR 0027; docs/plan/week-8.md,
-- session 1).
--
-- They hold IDs, statuses, reason codes and times: no name, no amount, no document text. Every
-- one leaves out test claims, those created by a subject starting "test-" (ADR 0026). A view
-- reads its tables as its owner, so claims_dashboard gets the reporting schema and these views
-- and no table. The targets are Sai's (week 8, "Decide first" item 2), so changing one is a new
-- migration.
--
-- "Unchanged" and "became failed" are claims.updated_at, which the claims_bump_version trigger
-- sets on every update.
--
-- The role comes from db/init/dashboard/role.sql, which `dev up` and `dev migrate` run on a
-- volume that existed before it. claims_app gets nothing here. scripts/db-check.sh holds
-- claims_dashboard's privileges and the views' columns, and fails on any difference.
BEGIN;

CREATE SCHEMA reporting;

-- A review task nobody has decided, on a claim submitted more than 10 days ago. The wording
-- settles within 15 days of submission (clause 16), so this leaves five.
CREATE VIEW reporting.review_tasks_past_target AS
SELECT c.id                                               AS claim_id,
       t.id                                               AS task_id,
       c.status                                           AS claim_status,
       t.status                                           AS task_status,
       array_to_string(t.reason_codes, ', ')              AS reason_codes,
       c.submitted_at,
       extract(epoch FROM now() - c.submitted_at)::bigint AS age_seconds
FROM public.review_tasks t
JOIN public.claims c ON c.id = t.claim_id
WHERE t.status <> 'decided'
  AND c.submitted_at < now() - interval '10 days'
  AND NOT starts_with(c.created_by, 'test-');

-- Every failed claim, and every claim a workflow should be moving that hasn't changed for more
-- than 2 hours. alerting is true for a stuck claim and for one that failed in the last 24
-- hours: failed has no way out, so older failures are listed and don't hold an alert on.
CREATE VIEW reporting.failed_and_stuck_claims AS
SELECT c.id                                             AS claim_id,
       c.status,
       'failed'::text                                   AS problem,
       f.reason                                         AS reason_code,
       c.updated_at                                     AS since,
       extract(epoch FROM now() - c.updated_at)::bigint AS age_seconds,
       c.updated_at > now() - interval '24 hours'       AS alerting
FROM public.claims c
-- Only the code: an event's details can hold amounts.
LEFT JOIN LATERAL (
    SELECT e.details ->> 'reason' AS reason
    FROM public.audit_events e
    WHERE e.claim_id = c.id AND e.action = 'claim.status_changed' AND e.details ->> 'to' = 'failed'
    ORDER BY e.seq DESC
    LIMIT 1
) f ON true
WHERE c.status = 'failed'
  AND NOT starts_with(c.created_by, 'test-')
UNION ALL
SELECT c.id,
       c.status,
       'stuck'::text,
       NULL::text,
       c.updated_at,
       extract(epoch FROM now() - c.updated_at)::bigint,
       true
FROM public.claims c
WHERE c.status IN ('submitted', 'validating', 'extracting', 'adjudicating')
  AND c.updated_at < now() - interval '2 hours'
  AND NOT starts_with(c.created_by, 'test-');

-- A claim still waiting for documents 5 minutes after they were due. The workflow's own timer
-- moves it on, so one that stays is a stuck workflow.
CREATE VIEW reporting.overdue_document_requests AS
SELECT c.id                                         AS claim_id,
       c.status,
       array_to_string(r.types, ', ')               AS requested_types,
       r.due_at,
       extract(epoch FROM now() - r.due_at)::bigint AS age_seconds
FROM public.document_requests r
JOIN public.claims c ON c.id = r.claim_id
WHERE c.status = 'awaiting_documents'
  AND r.due_at < now() - interval '5 minutes'
  AND NOT starts_with(c.created_by, 'test-');

CREATE VIEW reporting.claims_by_status AS
SELECT status, count(*) AS claims
FROM public.claims
WHERE NOT starts_with(created_by, 'test-')
GROUP BY status;

-- What the dashboard may do. Keep scripts/db-check.sh in step with this list.
GRANT USAGE ON SCHEMA reporting TO claims_dashboard;
GRANT SELECT ON reporting.review_tasks_past_target, reporting.failed_and_stuck_claims,
    reporting.overdue_document_requests, reporting.claims_by_status TO claims_dashboard;

COMMIT;
