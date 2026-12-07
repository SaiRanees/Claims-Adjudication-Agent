import createClient, { type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema";

export type Claim = components["schemas"]["Claim"];
export type ClaimStatus = components["schemas"]["ClaimStatus"];
export type Adjudication = components["schemas"]["Adjudication"];
export type DocumentRequest = components["schemas"]["DocumentRequest"];
export type DocumentContentType =components["schemas"]["DocumentContentType"];
type Problem = components["schemas"]["Problem"];

// The bearer token lives here, in memory only: never in storage, a cookie or the URL (ADR 0021).
let bearer = "";
export function setToken(token: string): void {
  bearer = token.trim();
}

const auth: Middleware = {
  onRequest({ request }) {
    if (bearer) request.headers.set("Authorization", `Bearer ${bearer}`);
    return request;
  },
};

// The API shares the page's origin: the dev server proxies /v1 to it.
export const api = createClient<paths>({ baseUrl: window.location.origin });
api.use(auth);

/** ApiError is a problem the API answered with (RFC 9457), or a request that never got one. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    detail: string,
  ) {
    super(detail);
  }
}

/** failure turns an openapi-fetch error answer into an ApiError. */
export function failure(what: string, response: Response, problem: unknown): ApiError {
  const p = (problem ?? {}) as Partial<Problem>;
  const why = p.detail ?? p.title ?? response.statusText;
  return new ApiError(response.status, p.code ?? "", `${what}: ${response.status}${p.code ? ` ${p.code}` : ""}${why ? `, ${why}` : ""}`);
}

/** getClaim reads the claim as it is now. */
export async function getClaim(claimId: string): Promise<Claim> {
  const { data, error, response } = await api.GET("/v1/claims/{claimId}", { params: { path: { claimId } } });
  if (!data) throw failure("Reading the claim", response, error);
  return data;
}

/** getAdjudication reads the claim's latest adjudication, or null when it has none (404). */
export async function getAdjudication(claimId: string): Promise<Adjudication | null> {
  const { data, error, response } = await api.GET("/v1/claims/{claimId}/adjudication", { params: { path: { claimId } } });
  if (response.status === 404) return null;
  if (!data) throw failure("Reading the adjudication", response, error);
  return data;
}

export type ReviewTask = components["schemas"]["ReviewTask"];
export type ReviewTaskPage = components["schemas"]["ReviewTaskPage"];
export type ReviewDecisionRequest = components["schemas"]["ReviewDecisionRequest"];
export type ReviewOutcome = components["schemas"]["ReviewOutcome"];
export type DecisionReasonCode = components["schemas"]["DecisionReasonCode"];
export type InputField = components["schemas"]["InputField"];
export type InputChange = components["schemas"]["InputChange"];
export type AuditEvent = components["schemas"]["AuditEvent"];
export type LineItem = components["schemas"]["LineItem"];

/** listReviewTasks reads one page of the review queue, oldest submission first (ADR 0024). */
export async function listReviewTasks(query: { claimId?: string; cursor?: string }): Promise<ReviewTaskPage> {
  const { data, error, response } = await api.GET("/v1/review-tasks", { params: { query } });
  if (!data) throw failure("Reading the review queue", response, error);
  return data;
}

/** takeTask leases the task to the caller for 30 minutes, or renews their lease. */
export async function takeTask(taskId: string): Promise<ReviewTask> {
  const { data, error, response } = await api.POST("/v1/review-tasks/{taskId}/claim", { params: { path: { taskId } } });
  if (!data) throw failure("Taking the task", response, error);
  return data;
}

/** decide records the reviewer's decision on a task they hold. */
export async function decide(taskId: string, body: ReviewDecisionRequest): Promise<ReviewTask> {
  const { data, error, response } = await api.POST("/v1/review-tasks/{taskId}/decision", { params: { path: { taskId } }, body });
  if (!data) throw failure("Recording the decision", response, error);
  return data;
}

/** listAuditEvents reads the claim's whole audit trail, oldest first, a page at a time. */
export async function listAuditEvents(claimId: string): Promise<AuditEvent[]> {
  const events: AuditEvent[] = [];
  let cursor: string | undefined;
  do {
    const { data, error, response } = await api.GET("/v1/claims/{claimId}/audit", {
      params: { path: { claimId }, query: { limit: 100, ...(cursor ? { cursor } : {}) } },
    });
    if (!data) throw failure("Reading the audit trail", response, error);
    events.push(...data.items);
    cursor = data.nextCursor;
  } while (cursor);
  return events;
}
