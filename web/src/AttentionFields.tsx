import { useState } from "react";

type Answer = string | number | boolean | string[];
export type Answers = Record<string, Answer>;

export type Field = {
  key: string;
  type:
    "string" | "boolean" | "number" | "integer" | "multiselect" | "external";
  title?: string;
  description?: string;
  options?: { value: string; label: string; description?: string }[];
  required?: boolean;
  custom?: boolean;
  default?: Answer;
  when?: { key: string; op: "eq" | "neq"; value: string | number | boolean }[];
  minLength?: number;
  maxLength?: number;
  minItems?: number;
  maxItems?: number;
  minimum?: number;
  maximum?: number;
  format?: "email" | "uri" | "date" | "date-time";
  placeholder?: string;
};

export function defaultAnswers(fields: Field[]): Answers {
  return Object.fromEntries(
    fields.flatMap((field) =>
      field.default === undefined ? [] : [[field.key, field.default]],
    ),
  );
}

export function prepareAnswers(fields: Field[], values: Answers) {
  const answers: Answers = Object.create(null);
  const active = fields.filter((field) => {
    const visible = (field.when ?? []).every(({ key, op, value }) => {
      const answer = answers[key];
      if (answer === undefined) return false;
      const match = Array.isArray(answer)
        ? typeof value === "string" && answer.includes(value)
        : answer === value;
      return op === "eq" ? match : !match;
    });
    if (visible && Object.hasOwn(values, field.key)) {
      const value = values[field.key];
      if (value !== "" && (!Array.isArray(value) || value.length > 0))
        answers[field.key] = value;
    }
    return visible;
  });
  return { active, answers };
}

export function fieldError(field: Field, answer: Answer | undefined) {
  const empty =
    answer === undefined ||
    answer === "" ||
    (Array.isArray(answer) && !answer.length);
  if (empty) return field.required || (field.minItems ?? 0) > 0;
  if (Array.isArray(answer))
    return (
      answer.length < (field.minItems ?? 0) ||
      answer.length > (field.maxItems ?? Infinity)
    );
  if (typeof answer === "number")
    return (
      answer < (field.minimum ?? -Infinity) ||
      answer > (field.maximum ?? Infinity) ||
      (field.type === "integer" && !Number.isInteger(answer))
    );
  if (typeof answer === "string")
    return (
      answer.length < (field.minLength ?? 0) ||
      answer.length > (field.maxLength ?? Infinity)
    );
  return false;
}

function Options({
  field,
  value,
  update,
}: {
  field: Field;
  value?: Answer;
  update: (value: Answer | undefined) => void;
}) {
  const [custom, setCustom] = useState("");
  const options = field.options ?? [];
  const addCustom = () => {
    const choice = custom.trim();
    if (choice && !selected.includes(choice)) {
      update([...selected, choice]);
      setCustom("");
    }
  };
  const multiselect = field.type === "multiselect";
  const selected = Array.isArray(value) ? value : [];
  const chosenOption = options.find((option) => option.value === value);
  const other = selected.filter(
    (choice) => !options.some((option) => option.value === choice),
  );
  if (!multiselect) {
    return (
      <>
        <label>
          선택지
          <select
            value={chosenOption?.value ?? ""}
            onChange={(e) => update(e.target.value || undefined)}
          >
            <option value="">선택하세요</option>
            {options.map((option) => (
              <option value={option.value} key={option.value}>
                {option.label}
                {option.description && ` · ${option.description}`}
              </option>
            ))}
          </select>
        </label>
        {field.custom && (
          <label>
            직접 입력
            <input
              value={typeof value === "string" && !chosenOption ? value : ""}
              onChange={(e) => update(e.target.value || undefined)}
            />
          </label>
        )}
      </>
    );
  }
  return (
    <>
      {options.map((option) => (
        <label className="attention-option" key={option.value}>
          <input
            type="checkbox"
            checked={selected.includes(option.value)}
            onChange={(e) =>
              update(
                e.target.checked
                  ? [...selected, option.value]
                  : selected.filter((choice) => choice !== option.value),
              )
            }
          />
          <span>
            {option.label}
            {option.description && <small> {option.description}</small>}
          </span>
        </label>
      ))}
      {field.custom && (
        <div className="attention-custom">
          {other.map((choice) => (
            <button
              type="button"
              key={choice}
              onClick={() =>
                update(selected.filter((value) => value !== choice))
              }
            >
              {choice} 지우기
            </button>
          ))}
          <label>
            직접 입력
            <input
              value={custom}
              onChange={(e) => setCustom(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  addCustom();
                }
              }}
            />
          </label>
          <button
            type="button"
            disabled={!custom.trim() || selected.includes(custom.trim())}
            onClick={addCustom}
          >
            추가
          </button>
        </div>
      )}
    </>
  );
}

export function FieldControl({
  field,
  value,
  update,
}: {
  field: Field;
  value?: Answer;
  update: (answer: Answer | undefined) => void;
}) {
  const title = (field.title || field.key) + (field.required ? " (필수)" : "");
  if (field.type === "external")
    return (
      <p>
        {title}
        {field.description && ` · ${field.description}`}
      </p>
    );
  let control;
  if (
    field.type === "multiselect" ||
    (field.type === "string" && !!field.options?.length)
  ) {
    control = <Options field={field} value={value} update={update} />;
  } else if (field.type === "boolean") {
    control = (
      <select
        aria-label={title}
        value={typeof value === "boolean" ? String(value) : ""}
        onChange={(e) =>
          update(e.target.value ? e.target.value === "true" : undefined)
        }
      >
        <option value="">선택하세요</option>
        <option value="true">예</option>
        <option value="false">아니요</option>
      </select>
    );
  } else if (field.type === "number" || field.type === "integer") {
    control = (
      <input
        aria-label={title}
        type="number"
        min={field.minimum}
        max={field.maximum}
        step={field.type === "integer" ? 1 : "any"}
        value={typeof value === "number" ? value : ""}
        onChange={(e) =>
          update(
            Number.isFinite(e.target.valueAsNumber)
              ? e.target.valueAsNumber
              : undefined,
          )
        }
      />
    );
  } else {
    const type =
      field.format === "email"
        ? "email"
        : field.format === "uri"
          ? "url"
          : field.format === "date"
            ? "date"
            : "text";
    control = (
      <input
        aria-label={title}
        type={type}
        value={typeof value === "string" ? value : ""}
        placeholder={
          field.placeholder ??
          (field.format === "date-time" ? "YYYY-MM-DDThh:mm:ssZ" : undefined)
        }
        minLength={field.minLength}
        maxLength={field.maxLength}
        onChange={(e) => update(e.target.value)}
      />
    );
  }
  return (
    <fieldset className="attention-field">
      <legend>{title}</legend>
      {field.description && <p>{field.description}</p>}
      {control}
    </fieldset>
  );
}
