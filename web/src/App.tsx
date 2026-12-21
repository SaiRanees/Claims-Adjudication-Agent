import { useEffect, useRef, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  getAdjudication,
  getClaim,
  setToken,
  type Adjudication,
  type Claim,
  type ClaimStatus,
  type DocumentRequest,
} from "./api/client";
import { Field } from "./Field";
import { formatPaise, parsePaise } from "./money";
import { ReviewDesk } from "./Review";
import { roleOf } from "./role";
import { awaitChecks, createClaim, sendFile, submit, type ClaimInput } from "./upload";

// One page with no router (ADR 0021). The bearer token decides what it shows: a submitter's
// token, a form for the claim and its files, the upload, and then the claim's status, polled
// every two seconds while it moves, with its proposed adjudication and the reasons a person is
// looking at it; a reviewer's or an admin's, the review desk (Review.tsx).

export function App() {
  const [token, setTokenText] = useState("");
  const role = roleOf(token);
  const reviewing = role === "reviewer" || role === "admin";
  const heading = reviewing ? "Review claims" : "Submit a claim";
  // The tab's title is the page's heading, so it follows the mode the token picks.
  useEffect(() => {
    document.title = heading;
  }, [heading]);
  return (
    <main>
      <h1>{heading}</h1>
      <fieldset>
        <legend>Access</legend>
        <Field
          label="Bearer token"
          name="token"
          type="password"
          autoComplete="off"
          required
          value={token}
          onChange={(e) => {
            setTokenText(e.target.value);
            setToken(e.target.value);
          }}
          hint="From go run ./cmd/dev token submitter, or token reviewer for the review desk. Kept in this page's memory only."
        />
      </fieldset>
      {reviewing ? <ReviewDesk key={token} canDecide={role === "reviewer"} /> : <SubmitClaim token={token} />}
    </main>
  );
}

const settled: ReadonlySet<ClaimStatus> = new Set(["in_review", "decided", "closed", "rejected", "failed"]);
const reviewed: ReadonlySet<ClaimStatus> = new Set(["in_review", "decided", "closed"]);

type Phase = { kind: "idle" } | { kind: "sending" } | { kind: "watching"; claimId: string } | { kind: "error" };

function SubmitClaim({ token }: { token: string }) {
  const [phase, setPhase] = useState<Phase>({ kind: "idle" });
  const [message, setMessage] = useState("");
  // One key per claim the form describes, so a retry after a failure finds the same claim.
  const key = useRef<{ input: string; key: string } | null>(null);
  // The status line, which takes focus once the form is sent so it stays in view (and is read
  // out) while the claim moves, below a form taller than the window.
  const statusLine = useRef<HTMLParagraphElement>(null);
  const showStatus = () => {
    statusLine.current?.focus({ preventScroll: true });
    statusLine.current?.scrollIntoView({ block: "center" });
  };

  async function onSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    const text = (name: string) => String(form.get(name) ?? "").trim();
    const paise = parsePaise(text("claimedAmount"));
    const files = form.getAll("files").filter((f): f is File => f instanceof File && f.size > 0);
    if (paise === null || paise < 1) {
      setPhase({ kind: "error" });
      setMessage("The claimed amount must be rupees, such as 137088.00.");
      showStatus();
      return;
    }
    if (files.length === 0) {
      setPhase({ kind: "error" });
      setMessage("Pick at least one file.");
      showStatus();
      return;
    }
    if (!token.trim()) {
      setPhase({ kind: "error" });
      setMessage("Paste a bearer token first.");
      showStatus();
      return;
    }
    const input: ClaimInput = {
      memberId: text("memberId"),
      admittedOn: text("admittedOn"),
      dischargedOn: text("dischargedOn"),
      hospitalName: text("hospitalName"),
      claimedAmountPaise: paise,
    };
    const fingerprint = JSON.stringify(input);
    if (key.current?.input !== fingerprint) key.current = { input: fingerprint, key: crypto.randomUUID() };
    const idempotencyKey = key.current.key;

    setPhase({ kind: "sending" });
    showStatus();
    try {
      setMessage("Creating the claim…");
      const id = await createClaim(input, idempotencyKey);
      for (const [i, f] of files.entries()) {
        setMessage(`Uploading ${f.name} (${i + 1} of ${files.length})…`);
        await sendFile(id, f);
      }
      setMessage("Waiting for the files to be checked…");
      await awaitChecks(id, files.length);
      setMessage("Submitting…");
      await submit(id);
      setMessage("Submitted.");
      setPhase({ kind: "watching", claimId: id });
    } catch (err) {
      setPhase({ kind: "error" });
      setMessage(err instanceof Error ? err.message : String(err));
      showStatus();
    }
  }

  const watching = phase.kind === "watching" ? phase.claimId : null;
  const claim = useQuery({
    queryKey: ["claim", watching],
    queryFn: () => getClaim(watching ?? ""),
    enabled: watching !== null,
    refetchInterval: (q) => (q.state.data && settled.has(q.state.data.status) ? false : 2000),
  });
  const status = claim.data?.status;
  const adjudication = useQuery({
    queryKey: ["adjudication", watching, status],
    queryFn: () => getAdjudication(watching ?? ""),
    enabled: watching !== null && status !== undefined && reviewed.has(status),
  });

  const live =
    phase.kind === "watching" && status
      ? `Claim status: ${status}${claim.error ? ` (reading it failed: ${claim.error.message})` : ""}`
      : message;

  return (
    <>
      <form onSubmit={onSubmit}>
        <fieldset>
          <legend>Claim</legend>
          <Field label="Member ID" name="memberId" required />
          <Field label="Admitted on" name="admittedOn" type="date" required />
          <Field label="Discharged on" name="dischargedOn" type="date" required />
          <Field label="Hospital" name="hospitalName" required />
          <Field label="Claimed amount (₹)" name="claimedAmount" inputMode="decimal" required hint="Rupees, such as 137088.00." />
          <Field
            label="Files"
            name="files"
            type="file"
            multiple
            accept="application/pdf,image/jpeg,image/png"
            required
            hint="PDF, JPEG or PNG, in the packet's order."
          />
        </fieldset>
        <button type="submit" disabled={phase.kind === "sending"}>
          Upload and submit
        </button>
      </form>

      <p
        ref={statusLine}
        tabIndex={-1}
        role={phase.kind === "error" ? "alert" : "status"}
        aria-live={phase.kind === "error" ? undefined : "polite"}
        className={phase.kind === "error" ? "status error" : "status"}
      >
        {live}
      </p>

      {claim.data && <ClaimView claim={claim.data} adjudication={adjudication.data ?? null} loaded={adjudication.isFetched} />}
    </>
  );
}

function ClaimView({ claim, adjudication, loaded }: { claim: Claim; adjudication: Adjudication | null; loaded: boolean }) {
  const reasons = [...new Set([...(claim.reviewReasonCodes ?? []), ...(adjudication?.reasonCodes ?? [])])].sort();
  return (
    <section aria-labelledby="claim-heading">
      <h2 id="claim-heading">Claim {claim.id}</h2>

      <h3 id="timeline-heading">Status timeline</h3>
      <ol aria-labelledby="timeline-heading">
        {claim.timeline.map((e, i) => (
          <li key={`${i}-${e.status}`}>
            <code>{e.status}</code> <time dateTime={e.at}>{new Date(e.at).toLocaleString()}</time>
          </li>
        ))}
      </ol>

      {claim.status === "awaiting_documents" && claim.documentRequest && (
        <AskedForDocuments claim={claim} request={claim.documentRequest} />
      )}

      {reviewed.has(claim.status) && (
        <div className="proposed">
          <h3>Proposed: a person decides.</h3>
          <h4 id="reasons-heading">Reasons for review</h4>
          {reasons.length > 0 ? (
            <ul aria-labelledby="reasons-heading">
              {reasons.map((r) => (
                <li key={r}>
                  <code>{r}</code>
                </li>
              ))}
            </ul>
          ) : (
            <p>None found; a person still reviews every claim.</p>
          )}
          {claim.totals && (
            <dl className="totals" aria-label="Totals">
              <dt>Claimed</dt>
              <dd>{formatPaise(claim.totals.claimedPaise)}</dd>
              <dt>Deducted</dt>
              <dd>{formatPaise(claim.totals.deductedPaise)}</dd>
              <dt>Payable</dt>
              <dd>{formatPaise(claim.totals.payablePaise)}</dd>
            </dl>
          )}
          {loaded && !adjudication && <p>No adjudication: the rules engine couldn't run this claim. The reasons say why.</p>}
          {adjudication && <AdjudicationView a={adjudication} />}
        </div>
      )}
    </section>
  );
}

// What the ask names, in the words a member reads (ADR 0025). The types are the contract's.
const askedLabels: Record<DocumentRequest["types"][number], string> = {
  claim_form: "Claim form",
  discharge_summary: "Discharge summary",
  hospital_bill: "Hospital bill",
  payment_receipt: "Payment receipt",
  kyc: "KYC form",
};

/**
 * The claim is waiting for documents: what was asked for, when the wait ends, and a form to add
 * files and submit again. The claim then goes back to submitted and its workflow regroups the
 * pages, without asking a second time; at the due time it goes on with what it has.
 */
function AskedForDocuments({ claim, request }: { claim: Claim; request: DocumentRequest }) {
  const queryClient = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [failed, setFailed] = useState(false);

  async function onAdd(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    const files = new FormData(form).getAll("more").filter((f): f is File => f instanceof File && f.size > 0);
    if (files.length === 0) {
      setFailed(true);
      setMessage("Pick at least one file to add.");
      return;
    }
    setBusy(true);
    setFailed(false);
    try {
      for (const [i, f] of files.entries()) {
        setMessage(`Uploading ${f.name} (${i + 1} of ${files.length})…`);
        await sendFile(claim.id, f);
      }
      setMessage("Waiting for the files to be checked…");
      await awaitChecks(claim.id, claim.documents.length + files.length);
      setMessage("Submitting again…");
      await submit(claim.id);
      setMessage("Submitted again.");
      form.reset();
      await queryClient.invalidateQueries({ queryKey: ["claim", claim.id] });
    } catch (err) {
      setFailed(true);
      setMessage(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-labelledby="asked-heading" className="asked">
      <h3 id="asked-heading">Documents needed</h3>
      <p>
        The claim is waiting for these documents. It goes on without them at{" "}
        <time dateTime={request.dueAt}>{new Date(request.dueAt).toLocaleString()}</time>.
      </p>
      <ul aria-label="Documents asked for">
        {request.types.map((t) => (
          <li key={t}>{askedLabels[t]}</li>
        ))}
      </ul>
      <form onSubmit={onAdd}>
        <Field
          label="Add files"
          name="more"
          type="file"
          multiple
          accept="application/pdf,image/jpeg,image/png"
          hint="PDF, JPEG or PNG. The claim is submitted again with them."
        />
        <button type="submit" disabled={busy}>
          Add and submit again
        </button>
      </form>
      {/* Not role="status" while it works: the page's one status line is the claim's, which the tests and a
          screen reader follow. A failure is an alert. */}
      <p role={failed ? "alert" : undefined} aria-live={failed ? undefined : "polite"} className={failed ? "status error" : "status"}>
        {message}
      </p>
    </section>
  );
}

function AdjudicationView({ a }: { a: Adjudication }) {
  return (
    <>
      <h4 id="lines-heading">Lines</h4>
      <table aria-labelledby="lines-heading">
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
          </tr>
        </thead>
        <tbody>
          {a.lineItems.map((l) => (
            <tr key={l.id}>
              <th scope="row">{l.label}</th>
              <td>{l.description}</td>
              <td>{l.category}</td>
              <td className="money">{formatPaise(l.amountPaise)}</td>
              <td className="money">{formatPaise(l.payablePaise)}</td>
              <td>{l.clauseIds.join(", ")}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <h4 id="adjustments-heading">Adjustments</h4>
      {a.adjustments.length > 0 ? (
        <ul aria-labelledby="adjustments-heading">
          {a.adjustments.map((x) => (
            <li key={x.id}>
              {x.explanation} ({formatPaise(x.deductedPaise)})
            </li>
          ))}
        </ul>
      ) : (
        <p>None.</p>
      )}
    </>
  );
}
