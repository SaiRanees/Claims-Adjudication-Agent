import { useId, type InputHTMLAttributes } from "react";

type FieldProps = { label: string; name?: string; hint?: string } & Omit<InputHTMLAttributes<HTMLInputElement>, "name">;

/** Field is a labelled input with an optional hint the input is described by. */
export function Field({ label, name, hint, ...input }: FieldProps) {
  const id = useId();
  // The hint sits beside the label, not inside it: inside, it would be part of the input's name
  // as well as its description (aria-describedby), and a screen reader would read it twice.
  return (
    <div className="field">
      <label htmlFor={id}>
        {label}
        <input id={id} name={name} aria-describedby={hint ? `${id}-hint` : undefined} {...input} />
      </label>
      {hint && <small id={`${id}-hint`}>{hint}</small>}
    </div>
  );
}
