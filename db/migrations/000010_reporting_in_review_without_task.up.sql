-- The gap ADR 0027 recorded: a claim in review with no review task to act on (docs/plan/week-8.md,
-- session 3).
--
-- A reviewer's decision marks the task decided, and the claim's workflow then opens the next
-- version's task (RecomputeClaim) or moves the claim to decided (FinalizeClaim). Both take
-- seconds. A claim that is still in_review with every task decided has had its decision
-- recorded and nothing done with it: the workflow stopped between the two, and no person has
-- anything to open. failed_and_stuck_claims doesn't see it, because the claim's status is one a
-- person normally holds, so only a view of its own does.
--
-- The target is 2 hours, the stuck-claim rule's (migration 000009); a different one is a new
-- migration. "Since" is when the claim's last task was decided, or the claim's last change when
-- it has no task at all. Like every reporting view it holds IDs, statuses and times, and leaves
-- out test claims (ADR 0026). last_outcome is the reviewer's choice (approve, correct or
-- override), never a figure.
--
-- scripts/db-check.sh holds claims_dashboard's grants and this view's columns, and fails on
-- any difference.
BEGIN;

CREATE VIEW reporting.in_review_without_task AS
SELECT c.id                                                                      AS claim_id,
       c.status                                                                  AS claim_status,
       coalesce(d.outcome, '')                                                   AS last_outcome,
       coalesce(d.decided_at, c.updated_at)                                      AS since,
       extract(epoch FROM now() - coalesce(d.decided_at, c.updated_at))::bigint AS age_seconds
FROM public.claims c
LEFT JOIN LATERAL (
    SELECT t.outcome, t.decided_at
    FROM public.review_tasks t
    WHERE t.claim_id = c.id AND t.status = 'decided'
    ORDER BY t.decided_at DESC
    LIMIT 1
) d ON true
WHERE c.status = 'in_review'
  AND NOT EXISTS (SELECT 1 FROM public.review_tasks t WHERE t.claim_id = c.id AND t.status <> 'decided')
  AND coalesce(d.decided_at, c.updated_at) < now() - interval '2 hours'
  AND NOT starts_with(c.created_by, 'test-');

-- What the dashboard may do. Keep scripts/db-check.sh in step with this list.
GRANT SELECT ON reporting.in_review_without_task TO claims_dashboard;

COMMIT;
