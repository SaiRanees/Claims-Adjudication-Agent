import { useId, useRef, useState, type FormEvent } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import {
  decide,
  getAdjudication,
  getClaim,
  listAuditEvents,
  listReviewTasks,
  takeTask,
  type Adjudication,
  type AuditEvent,
  type Claim,
  type DecisionReasonCode,
  type InputChange,
  type InputField,
  type LineItem,
  type ReviewOutcome,
  type ReviewTask,
} from "./api/client";
import { Field } from "./Field";
import { formatPaise, parsePaise } from "./money";

// The review desk (week 6, session 7; ADR 0024): the queue, a task's claim with its flagged
// lines first, the adjustments and the audit trail, and the decision form. A reviewer changes
// inputs, never totals: the engine recomputes the payable as a new version on a new task, and
// approving that version pays it. The form has no input for a total.

// Which reason codes and which inputs each outcome takes (api/openapi.yaml, ADR 0024).
const misread: DecisionReasonCode[] = ["misread_amount", "misread_quantity", "misread_unit_price", "misread_date"];
const wrong: DecisionReasonCode[] = ["wrong_category", "wrong_item_list", "wrong_treatment", "wrong_eye", "wrong_condition"];
const reasonsFor: Record<ReviewOutcome, DecisionReasonCode[]> = {
  approve: ["verified", "denial_confirmed"],
  correct: misread,
  override: [...misread, ...wrong],
};
const misreadFields: InputField[] = ["amountPaise", "quantity", "unitPricePaise", "serviceDate"];
const judgmentFields: InputField[] = ["category", "itemList", "treatment", "eye", "preExisting", "listedGroup", "accident"];
const fieldsFor: Record<ReviewOutcome, InputField[]> = { approve: [], correct: misreadFields, override: [...misreadFields, ...judgmentFields] };
const claimLevel: ReadonlySet<InputField> = new Set(["preExisting", "listedGroup", "accident"]);
const rupeeFields: ReadonlySet<InputField> = new Set(["amountPaise", "unitPricePaise"]);
const fieldNames: Record<InputField, string> = {
  amountPaise: "Line amount (₹)",
  quantity: "Quantity",
  unitPricePaise: "Unit price (₹)",
  serviceDate: "Service date",
  category: "Category",
  itemList: "Annexure A list",
  treatment: "Treatment",
  eye: "Eye",
  preExisting: "Pre-existing condition",
  listedGroup: "Excl02 group",
  accident: "Accident",
};
const valueHints: Record<InputField, string> = {
  amountPaise: "Rupees, such as 1250.00, as the bill prints the line.",
  quantity: "A whole number.",
  unitPricePaise: "Rupees, such as 125.50.",
  serviceDate: "YYYY-MM-DD.",
  category: "The engine's category, such as road-ambulance.",
  itemList: "The list, such as I, or empty for none.",
  treatment: "The treatment's value, or empty for none.",
  eye: "left or right, or empty for none.",
  preExisting: "yes, no or unknown.",
  listedGroup: "The group's value, or empty for none.",
  accident: "true or false.",
};

/** After is what the desk waits for once a decision is recorded: the workflow's next step. */
type After = { claimId: string; decided: ReviewTask; outcome: ReviewOutcome };

export function ReviewDesk({ canDecide }: { canDecide: boolean }) {
  const [claimFilter, setClaimFilter] = useState("");
  const [current, setCurrent] = useState<ReviewTask | null>(null);
  const [after, setAfter] = useState<After | null>(null);
  const [message, setMessage] = useState("");
  const [failed, setFailed] = useState(false);
  const statusLine = useRef<HTMLParagraphElement>(null);
  const say = (text: string, error = false) => {
    setMessage(text);
    setFailed(error);
    statusLine.current?.focus({ preventScroll: true });
    statusLine.current?.scrollIntoView({ block: "center" });
  };

  async function take(task: ReviewTask) {
    say(`Taking the task on claim ${task.claimId}…`);
    try {
      const leased = await takeTask(task.id);
      setAfter(null);
      setCurrent(leased);
      say(`You hold the task on claim ${leased.claimId}, version ${leased.adjudicationVersion ?? "none"}, until ${time(leased.leaseExpiresAt)}.`);
    } catch (err) {
      say(err instanceof Error ? err.message : String(err), true);
    }
  }

  // Once a decision is in, the workflow recomputes (a new version on a new task) or finalizes
  // (decided, or a new version if the year's cover moved). Both are read every two seconds.
  const waiting = after !== null;
  const nextTasks = useQuery({
    queryKey: ["next-task", after?.decided.id],
    queryFn: () => listReviewTasks({ claimId: after?.claimId ?? "" }),
    enabled: waiting,
    refetchInterval: 2000,
  });
  const afterClaim = useQuery({
    queryKey: ["after-claim", after?.decided.id],
    queryFn: () => getClaim(after?.claimId ?? ""),
    enabled: waiting,
    refetchInterval: (q) => (q.state.data?.status === "decided" ? false : 2000),
  });
  const next = nextTasks.data?.items.find((t) => t.id !== after?.decided.id && t.status !== "decided");
  const settled = afterClaim.data?.status === "decided";

  let live = message;
  if (after && settled) live = `Claim status: decided`;
  else if (after && next) live = `Version ${next.adjudicationVersion ?? "none"} is ready for review.`;

  return (
    <>
      <section aria-labelledby="queue-heading">
        <h2 id="queue-heading">Review queue</h2>
        <form
          className="filter"
          onSubmit={(e: FormEvent<HTMLFormElement>) => {
            e.preventDefault();
            setClaimFilter(String(new FormData(e.currentTarget).get("claimId") ?? "").trim());
          }}
        >
          <Field label="Claim ID" name="claimId" hint="Only this claim's tasks; empty for the whole queue, oldest submission first." />
          <button type="submit">Show tasks</button>
        </form>
        <Queue claimId={claimFilter} canTake={canDecide} onTake={take} />
      </section>

      <p
        ref={statusLine}
        tabIndex={-1}
        role={failed ? "alert" : "status"}
        aria-live={failed ? undefined : "polite"}
        className={failed ? "status error" : "status"}
      >
        {live}
      </p>

      {after && next && !settled && (
        <button type="button" onClick={() => void take(next)}>
          Take version {next.adjudicationVersion ?? "none"}
        </button>
      )}
      {after && settled && afterClaim.data && <DecidedView claim={afterClaim.data} />}

      {current && (
        <TaskView
          key={current.id}
          task={current}
          canDecide={canDecide && after === null}
          onDecided={(decided, outcome) => {
            setAfter({ claimId: decided.claimId, decided, outcome });
            say(
              outcome === "approve"
                ? "Decision recorded: approved. The workflow is finalizing the claim…"
                : `Decision recorded: ${outcome}. The engine is recomputing the claim as a new version…`,
            );
          }}
          onError={(text) => say(text, true)}
        />
      )}
    </>
  );
}

function Queue({ claimId, canTake, onTake }: { claimId: string; canTake: boolean; onTake: (t: ReviewTask) => void }) {
  const queue = useInfiniteQuery({
    queryKey: ["queue", claimId],
    queryFn: ({ pageParam }) => listReviewTasks({ ...(claimId ? { claimId } : {}), ...(pageParam ? { cursor: pageParam } : {}) }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor,
  });
  if (queue.isPending) return <p>Reading the queue…</p>;
  if (queue.isError) return <p role="alert" className="error">{queue.error.message}</p>;
  const tasks = queue.data.pages.flatMap((p) => p.items);
  if (tasks.length === 0) return <p>{claimId ? "No undecided task on that claim." : "The queue is empty."}</p>;
  const now = Date.now();
  return (
    <>
      <table aria-label="Review queue">
        <thead>
          <tr>
            <th scope="col">Claim</th>
            <th scope="col">Version</th>
            <th scope="col">Reasons</th>
            <th scope="col" className="money">
              Claimed
            </th>
            <th scope="col">Waiting</th>
            <th scope="col">Status</th>
            <th scope="col">
              <span className="visually-hidden">Action</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {tasks.map((t) => (
            <tr key={t.id}>
              <th scope="row">
                <code>{t.claimId}</code>
              </th>
              <td>{t.adjudicationVersion ?? "none"}</td>
              <td>{t.reasonCodes.join(", ") || "none"}</td>
              <td className="money">{formatPaise(t.claimedPaise)}</td>
              <td>
                <time dateTime={t.createdAt} title={time(t.createdAt)}>
                  {waited(Date.parse(t.createdAt), now)}
                </time>
              </td>
              <td>{t.status}</td>
              <td>
                <button type="button" disabled={!canTake} onClick={() => onTake(t)}>
                  Take
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {queue.hasNextPage && (
        <button type="button" disabled={queue.isFetchingNextPage} onClick={() => void queue.fetchNextPage()}>
          Load more
        </button>
      )}
    </>
  );
}

function TaskView({
  task,
  canDecide,
  onDecided,
  onError,
}: {
  task: ReviewTask;
  canDecide: boolean;
  onDecided: (t: ReviewTask, outcome: ReviewOutcome) => void;
  onError: (text: string) => void;
}) {
  const claim = useQuery({ queryKey: ["review-claim", task.id], queryFn: () => getClaim(task.claimId) });
  const adjudication = useQuery({ queryKey: ["review-adjudication", task.id], queryFn: () => getAdjudication(task.claimId) });
  const trail = useQuery({ queryKey: ["review-audit", task.id], queryFn: () => listAuditEvents(task.claimId) });
  const reasons = [...new Set([...task.reasonCodes, ...(adjudication.data?.reasonCodes ?? [])])].sort();
  return (
    <section aria-labelledby="task-heading">
      <h2 id="task-heading">Claim {task.claimId}</h2>
      <p>
        Task version {task.adjudicationVersion ?? "none"}
        {adjudication.data && `, adjudicated under ${adjudication.data.rulePack}`}.
      </p>
      <h3 id="review-reasons-heading">Reasons for review</h3>
      {reasons.length > 0 ? (
        <ul aria-labelledby="review-reasons-heading">
          {reasons.map((r) => (
            <li key={r}>
              <code>{r}</code>
            </li>
          ))}
        </ul>
      ) : (
        <p>None found; a person still reviews every claim.</p>
      )}
      {claim.data?.totals && <Totals claim={claim.data} />}
      {adjudication.isPending && <p>Reading the adjudication…</p>}
      {adjudication.isError && <p role="alert" className="error">{adjudication.error.message}</p>}
      {adjudication.isSuccess && !adjudication.data && <p>No adjudication: the rules engine couldn't run this claim. The reasons say why.</p>}
      {adjudication.data && <ReviewLines a={adjudication.data} />}
      {trail.data && <AuditTrail events={trail.data} />}
      {trail.isError && <p role="alert" className="error">{trail.error.message}</p>}
      {claim.data && (
        <DecisionForm
          task={task}
          claim={claim.data}
          lines={adjudication.data?.lineItems ?? []}
          canDecide={canDecide}
          onDecided={onDecided}
          onError={onError}
        />
      )}
    </section>
  );
}

function Totals({ claim }: { claim: Claim }) {
  if (!claim.totals) return null;
  return (
    <dl className="totals" aria-label="Totals">
      <dt>Claimed</dt>
      <dd>{formatPaise(claim.totals.claimedPaise)}</dd>
      <dt>Deducted</dt>
      <dd>{formatPaise(claim.totals.deductedPaise)}</dd>
      <dt>Payable</dt>
      <dd>{formatPaise(claim.totals.payablePaise)}</dd>
    </dl>
  );
}

/** lineFlags are what flags a line: the draft's flags on it and the engine's flags that name it. */
function lineFlags(a: Adjudication, l: LineItem): string[] {
  return [...l.flags, ...a.flags.filter((f) => f.lineLabel === l.label).map((f) => f.code)];
}

function ReviewLines({ a }: { a: Adjudication }) {
  // Flagged lines first, each group in claim order (the sort is stable).
  const lines = [...a.lineItems].sort((x, y) => Number(lineFlags(a, y).length > 0) - Number(lineFlags(a, x).length > 0));
  const claimFlags = a.flags.filter((f) => !f.lineLabel);
  return (
    <>
      <h3 id="review-lines-heading">Lines, flagged first (version {a.version})</h3>
      <table aria-labelledby="review-lines-heading">
        <thead>
          <tr>
            <th scope="col">Line</th>
            <th scope="col">Description</th>
            <th scope="col">Category</th>
            <th scope="col" className="money">
              Billed
            </th>
            <th scope="col" className="money">
              Payable
            </th>
            <th scope="col">Clauses</th>
            <th scope="col" className="money">
              Confidence
            </th>
            <th scope="col">Flags</th>
          </tr>
        </thead>
        <tbody>
          {lines.map((l) => {
            const flags = lineFlags(a, l);
            return (
              <tr key={l.id} className={flags.length > 0 ? "flagged" : undefined}>
                <th scope="row">{l.label}</th>
                <td>{l.description}</td>
                <td>{l.category}</td>
                <td className="money">{formatPaise(l.amountPaise)}</td>
                <td className="money">{formatPaise(l.payablePaise)}</td>
                <td>{l.clauseIds.join(", ")}</td>
                <td className="money">{l.confidence}</td>
                <td>{flags.join(", ")}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {a.excludedLines && a.excludedLines.length > 0 && <ExcludedLines lines={a.excludedLines} />}
      <h3 id="claim-flags-heading">Claim flags</h3>
      {claimFlags.length > 0 ? (
        <ul aria-labelledby="claim-flags-heading">
          {claimFlags.map((f, i) => (
            <li key={`${i}-${f.code}`}>
              <code>{f.code}</code>
              {f.figurePaise !== undefined && ` (${formatPaise(f.figurePaise)})`}
            </li>
          ))}
        </ul>
      ) : (
        <p>None.</p>
      )}
      <h3 id="review-adjustments-heading">Adjustments</h3>
      {a.adjustments.length > 0 ? (
        <ul aria-labelledby="review-adjustments-heading">
          {a.adjustments.map((x) => (
            <li key={x.id}>
              {x.explanation} ({formatPaise(x.deductedPaise)}; {x.clauseId})
            </li>
          ))}
        </ul>
      ) : (
        <p>None.</p>
      )}
    </>
  );
}

/** ExcludedLines are the bill lines the engine didn't see, each repeating an earlier bill's line.
 * They are shown apart: they have no category or payable, and a decision can't change them. */
function ExcludedLines({ lines }: { lines: NonNullable<Adjudication["excludedLines"]> }) {
  return (
    <>
      <h3 id="excluded-heading">Left out as duplicates</h3>
      <p>Each repeats a line of an earlier bill. Only the earlier line is adjudicated.</p>
      <table aria-labelledby="excluded-heading">
        <thead>
          <tr>
            <th scope="col">Line</th>
            <th scope="col">Description</th>
            <th scope="col">Duplicate of</th>
            <th scope="col" className="money">
              Billed
            </th>
          </tr>
        </thead>
        <tbody>
          {lines.map((l) => (
            <tr key={l.id}>
              <th scope="row">{l.label}</th>
              <td>{l.description}</td>
              <td>{l.duplicateOf}</td>
              <td className="money">{formatPaise(l.amountPaise)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}

function AuditTrail({ events }: { events: AuditEvent[] }) {
  return (
    <>
      <h3 id="audit-heading">Audit trail</h3>
      <ol aria-labelledby="audit-heading" className="audit">
        {events.map((e) => (
          <li key={e.seq}>
            <time dateTime={e.occurredAt}>{time(e.occurredAt)}</time> <code>{e.action}</code> by {e.actorType} {e.actorId}
            {Object.keys(e.details).length > 0 && <small> {details(e.details)}</small>}
          </li>
        ))}
      </ol>
    </>
  );
}

type Draft = { key: number; field: InputField; lineItemId: string; value: string };

function DecisionForm({
  task,
  claim,
  lines,
  canDecide,
  onDecided,
  onError,
}: {
  task: ReviewTask;
  claim: Claim;
  lines: LineItem[];
  canDecide: boolean;
  onDecided: (t: ReviewTask, outcome: ReviewOutcome) => void;
  onError: (text: string) => void;
}) {
  const [outcome, setOutcome] = useState<ReviewOutcome>("approve");
  const [codes, setCodes] = useState<DecisionReasonCode[]>([]);
  const [changes, setChanges] = useState<Draft[]>([]);
  const [sending, setSending] = useState(false);
  const nextKey = useRef(1);
  const noteId = useId();
  const allowedFields = fieldsFor[outcome];

  function choose(o: ReviewOutcome) {
    setOutcome(o);
    setCodes((cs) => cs.filter((c) => reasonsFor[o].includes(c)));
    setChanges((ds) => (o === "approve" ? [] : ds.filter((d) => fieldsFor[o].includes(d.field))));
  }

  async function onSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (codes.length === 0) return onError("Pick at least one reason code.");
    if (outcome !== "approve" && changes.length === 0) return onError("A correction or an override changes at least one input.");
    const body: InputChange[] = [];
    for (const [i, d] of changes.entries()) {
      let value = d.value.trim();
      if (rupeeFields.has(d.field)) {
        const paise = parsePaise(value);
        if (paise === null) return onError(`Change ${i + 1}: the amount must be rupees, such as 1250.00.`);
        value = String(paise);
      }
      if (claimLevel.has(d.field)) body.push({ field: d.field, value });
      else if (!d.lineItemId) return onError(`Change ${i + 1}: pick the line it changes.`);
      else body.push({ field: d.field, lineItemId: d.lineItemId, value });
    }
    const note = String(new FormData(e.currentTarget).get("note") ?? "").trim();
    setSending(true);
    try {
      const decided = await decide(task.id, {
        outcome,
        reasonCodes: codes,
        claimVersion: claim.version,
        ...(outcome === "approve" ? {} : { changes: body }),
        ...(note ? { note } : {}),
      });
      onDecided(decided, outcome);
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setSending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} aria-labelledby="decision-heading" className="decision">
      <h3 id="decision-heading">Decision</h3>
      <p>
        Change inputs, never totals: the engine recomputes the payable as a new version, and approving that version pays
        it. Claim version {claim.version}.
      </p>
      <fieldset>
        <legend>Outcome</legend>
        {(["approve", "correct", "override"] as const).map((o) => (
          <label key={o} className="choice">
            <input type="radio" name="outcome" value={o} checked={outcome === o} onChange={() => choose(o)} />
            {o === "approve" ? "Approve" : o === "correct" ? "Correct" : "Override"}
          </label>
        ))}
      </fieldset>
      <fieldset>
        <legend>Reason codes</legend>
        {reasonsFor[outcome].map((c) => (
          <label key={c} className="choice">
            <input
              type="checkbox"
              name="reasonCodes"
              value={c}
              checked={codes.includes(c)}
              onChange={(e) => setCodes((cs) => (e.target.checked ? [...cs, c] : cs.filter((x) => x !== c)))}
            />
            {c}
          </label>
        ))}
      </fieldset>
      {outcome !== "approve" && (
        <fieldset>
          <legend>Changes</legend>
          {changes.map((d, i) => (
            <ChangeRow
              key={d.key}
              index={i}
              draft={d}
              fields={allowedFields}
              lines={lines}
              onChange={(next) => setChanges((ds) => ds.map((x) => (x.key === d.key ? next : x)))}
              onRemove={() => setChanges((ds) => ds.filter((x) => x.key !== d.key))}
            />
          ))}
          <button
            type="button"
            onClick={() =>
              setChanges((ds) => [...ds, { key: nextKey.current++, field: allowedFields[0] ?? "amountPaise", lineItemId: "", value: "" }])
            }
          >
            Add a change
          </button>
        </fieldset>
      )}
      <label htmlFor={noteId}>
        Note (optional)
        <textarea id={noteId} name="note" maxLength={2000} rows={2} />
      </label>
      <button type="submit" disabled={!canDecide || sending}>
        Record decision
      </button>
    </form>
  );
}

function ChangeRow({
  index,
  draft,
  fields,
  lines,
  onChange,
  onRemove,
}: {
  index: number;
  draft: Draft;
  fields: InputField[];
  lines: LineItem[];
  onChange: (d: Draft) => void;
  onRemove: () => void;
}) {
  const id = useId();
  const lineLevel = !claimLevel.has(draft.field);
  return (
    <div role="group" aria-label={`Change ${index + 1}`} className="change">
      {/* aria-labelledby names each select by its caption alone: a wrapping label would add the
          selected option's text to the name ("Field Line amount"). */}
      <label htmlFor={`${id}-field`}>
        <span id={`${id}-field-name`}>Field</span>
        <select id={`${id}-field`} aria-labelledby={`${id}-field-name`} value={draft.field} onChange={(e) => onChange({ ...draft, field: e.target.value as InputField })}>
          {fields.map((f) => (
            <option key={f} value={f}>
              {fieldNames[f]}
            </option>
          ))}
        </select>
      </label>
      {lineLevel && (
        <label htmlFor={`${id}-line`}>
          <span id={`${id}-line-name`}>Line</span>
          <select id={`${id}-line`} aria-labelledby={`${id}-line-name`} value={draft.lineItemId} onChange={(e) => onChange({ ...draft, lineItemId: e.target.value })}>
            <option value="">Pick a line</option>
            {lines.map((l) => (
              <option key={l.id} value={l.id}>
                {l.label} · {l.description}
              </option>
            ))}
          </select>
        </label>
      )}
      <Field label="New value" value={draft.value} onChange={(e) => onChange({ ...draft, value: e.target.value })} hint={valueHints[draft.field]} />
      <button type="button" onClick={onRemove}>
        Remove change {index + 1}
      </button>
    </div>
  );
}

function DecidedView({ claim }: { claim: Claim }) {
  return (
    <section aria-labelledby="decided-heading">
      <h2 id="decided-heading">Decided: claim {claim.id}</h2>
      <p>Decided {claim.decidedAt ? time(claim.decidedAt) : ""}. The approved version is paid, and its ledger entries are written.</p>
      <Totals claim={claim} />
    </section>
  );
}

function time(iso: string | undefined): string {
  return iso ? new Date(iso).toLocaleString() : "";
}

/** waited is how long since a moment, in the two largest units: "2 d 3 h", "5 h 12 min", "4 min". */
function waited(since: number, now: number): string {
  const minutes = Math.max(0, Math.floor((now - since) / 60_000));
  if (minutes < 1) return "under a minute";
  const d = Math.floor(minutes / 1440);
  const h = Math.floor((minutes % 1440) / 60);
  const m = minutes % 60;
  if (d > 0) return `${d} d ${h} h`;
  if (h > 0) return `${h} h ${m} min`;
  return `${m} min`;
}

/** details writes an event's details as key=value, with amounts in rupees. */
function details(d: AuditEvent["details"]): string {
  return Object.entries(d)
    .map(([k, v]) => `${k}=${k.endsWith("Paise") && typeof v === "number" ? formatPaise(v) : String(v)}`)
    .join(", ");
}
