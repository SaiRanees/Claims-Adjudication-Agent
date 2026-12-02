// Money is integer paise everywhere (CLAUDE.md, rule 1). These convert between paise and the
// rupees a person types or reads by working on the digits as text, never by dividing or
// multiplying a fractional number.

// At most 13 digits of rupees, so the paise stay well inside a safe integer.
const RUPEES = /^(\d{1,13})(?:\.(\d{1,2}))?$/;

/** parsePaise reads "1,37,088.00", "137088" or "137088.5" as paise, or null if it isn't an amount. */
export function parsePaise(text: string): number | null {
  const m = RUPEES.exec(text.trim().replaceAll(",", ""));
  if (!m) return null;
  const paise = Number(`${m[1]}${(m[2] ?? "").padEnd(2, "0")}`);
  return Number.isSafeInteger(paise) ? paise : null;
}

/** formatPaise writes paise as rupees with Indian digit grouping: 13708800 is "₹1,37,088.00". */
export function formatPaise(paise: number): string {
  if (!Number.isSafeInteger(paise) || paise < 0) return "—";
  const digits = String(paise).padStart(3, "0");
  const rupees = digits.slice(0, -2);
  const last3 = rupees.slice(-3);
  const rest = rupees.slice(0, -3);
  const grouped = rest ? `${rest.replace(/\B(?=(\d{2})+$)/g, ",")},${last3}` : last3;
  return `₹${grouped}.${digits.slice(-2)}`;
}
