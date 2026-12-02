import { api, failure, getClaim, type DocumentContentType } from "./api/client";

// The upload flow, as datagen upload does it through the same API: create the claim with an
// Idempotency-Key, then for each file in the order picked register it, PUT its bytes to the
// signed URL with the signed headers exactly, and complete it; wait for the worker's checks to
// accept every file; then submit. The order matters: it names the bills B1, B2 and so on.

export interface ClaimInput {
  memberId: string;
  admittedOn: string;
  dischargedOn: string;
  hospitalName: string;
  claimedAmountPaise: number;
}

const types: readonly DocumentContentType[] = ["application/pdf", "image/jpeg", "image/png"];

function contentType(f: File): DocumentContentType {
  const t = types.find((x) => x === f.type);
  if (!t) throw new Error(`${f.name}: only PDF, JPEG and PNG files can be uploaded`);
  return t;
}

async function sha256(bytes: ArrayBuffer): Promise<string> {
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(sum, (b) => b.toString(16).padStart(2, "0")).join("");
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** createClaim creates the claim once: the key is kept by the caller, so a retry finds it. */
export async function createClaim(input: ClaimInput, idempotencyKey: string): Promise<string> {
  const { data, error, response } = await api.POST("/v1/claims", {
    params: { header: { "Idempotency-Key": idempotencyKey } },
    body: input,
  });
  if (!data) throw failure("Creating the claim", response, error);
  return data.id;
}

/** sendFile registers one file, PUTs it to its signed URL and completes it. */
export async function sendFile(claimId: string, f: File): Promise<void> {
  const bytes = await f.arrayBuffer();
  const reg = await api.POST("/v1/claims/{claimId}/documents", {
    params: { path: { claimId } },
    body: { fileName: f.name, contentType: contentType(f), sizeBytes: bytes.byteLength, sha256: await sha256(bytes) },
  });
  if (!reg.data) throw failure(`Registering ${f.name}`, reg.response, reg.error);
  const { document, upload } = reg.data;
  const put = await fetch(upload.url, { method: upload.method, headers: upload.headers, body: bytes });
  if (!put.ok) throw new Error(`Uploading ${f.name}: the store answered ${put.status}`);
  const done = await api.POST("/v1/claims/{claimId}/documents/{documentId}/complete", {
    params: { path: { claimId, documentId: document.id } },
  });
  if (!done.data) throw failure(`Completing ${f.name}`, done.response, done.error);
  if (done.data.status === "rejected") {
    throw new Error(`${f.name} was rejected: ${done.data.rejectionReason ?? "no reason given"}`);
  }
}

/** awaitChecks waits until the worker has accepted every file, and fails on a rejected one. */
export async function awaitChecks(claimId: string, files: number, timeoutMs = 10 * 60_000): Promise<void> {
  const until = Date.now() + timeoutMs;
  for (;;) {
    const c = await getClaim(claimId);
    const rejected = c.documents.filter((d) => d.status === "rejected");
    if (rejected.length > 0) {
      throw new Error(`Not submitting: ${rejected.map((d) => `${d.fileName} (${d.rejectionReason ?? "rejected"})`).join(", ")}`);
    }
    if (c.documents.length >= files && c.documents.every((d) => d.status === "accepted")) return;
    if (Date.now() > until) throw new Error("The file checks didn't finish in time; is the worker running?");
    await sleep(1000);
  }
}

/** submit submits the claim, which starts its adjudication. */
export async function submit(claimId: string): Promise<void> {
  const { data, error, response } = await api.POST("/v1/claims/{claimId}/submit", { params: { path: { claimId } } });
  if (!data) throw failure("Submitting the claim", response, error);
}
