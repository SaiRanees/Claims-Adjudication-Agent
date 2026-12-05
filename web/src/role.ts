// Which view the page shows is the token's role: the submitter's form, or the reviewer's desk.
// The page reads the role from the token's payload only to choose the view; it never checks the
// signature, which the API does on every request (ADR 0008), so a forged role shows a view whose
// every call is refused.

export type Role = "submitter" | "reviewer" | "admin";

/** roleOf is the role a bearer token names, or null when it isn't a token the page can read. */
export function roleOf(token: string): Role | null {
  const payload = token.trim().split(".")[1];
  if (!payload) return null;
  try {
    const json = atob(payload.replaceAll("-", "+").replaceAll("_", "/").padEnd(Math.ceil(payload.length / 4) * 4, "="));
    const role: unknown = (JSON.parse(json) as { role?: unknown }).role;
    return role === "submitter" || role === "reviewer" || role === "admin" ? role : null;
  } catch {
    return null;
  }
}
