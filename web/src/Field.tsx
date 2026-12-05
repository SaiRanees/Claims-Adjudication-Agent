import { useId, type InputHTMLAttributes } from "react";

type FieldProps = { label: string; name?: string; hint?: string } & Omit<InputHTMLAttributes<HTMLInputElement>, "name">;

/** Field is a labelled input with an optional hint the input is described by. */
export function Field({ label, name, hint, ...input }: FieldProps) {
  const id = useId();
  return (
    <label htmlFor={id}>
      {label}
      <input id={id} name={name} aria-describedby={hint ? `${id}-hint` : undefined} {...input} />
      {hint && <small id={`${id}-hint`}>{hint}</small>}
    </label>
  );
}
