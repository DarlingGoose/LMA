import type { WidgetDefinition } from "~/types/widgets";

export type WidgetParameterSpec = NonNullable<
  WidgetDefinition["parameters"]
>[string];

export function widgetParameterDefaults(
  specs: WidgetDefinition["parameters"],
): Record<string, unknown> {
  const defaults: Record<string, unknown> = {};

  for (const [name, spec] of Object.entries(specs ?? {})) {
    const value = spec.default;

    if (value === undefined || value === "") continue;

    switch (spec.type.trim().toLowerCase()) {
      case "integer": {
        const parsed = Number(value);

        if (Number.isSafeInteger(parsed)) {
          defaults[name] = parsed;
        }

        break;
      }

      case "number": {
        const parsed = Number(value);

        if (Number.isFinite(parsed)) {
          defaults[name] = parsed;
        }

        break;
      }

      case "boolean":
        if (value === "true" || value === "false") {
          defaults[name] = value === "true";
        }

        break;

      case "":
      case "string":
        defaults[name] = value;
        break;
    }
  }

  return defaults;
}

export function missingWidgetParameters(
  specs: WidgetDefinition["parameters"],
  values: Record<string, unknown>,
): string[] {
  return Object.entries(specs ?? {})
    .filter(([name, spec]) => {
      if (!spec.required) return false;

      const value = values[name];

      return value === undefined || value === null || value === "";
    })
    .map(([name]) => name);
}

export function validateWidgetParameter(
  spec: WidgetParameterSpec,
  value: unknown,
): string | undefined {
  if (value === undefined || value === null || value === "") {
    return spec.required ? "This field is required." : undefined;
  }

  const type = spec.type.trim().toLowerCase();

  switch (type) {
    case "integer":
      if (typeof value !== "number" || !Number.isSafeInteger(value)) {
        return "Enter a valid integer.";
      }
      break;

    case "number":
      if (typeof value !== "number" || !Number.isFinite(value)) {
        return "Enter a valid number.";
      }
      break;

    case "boolean":
      if (typeof value !== "boolean") {
        return "Select true or false.";
      }
      break;

    case "":
    case "string":
      if (typeof value !== "string") {
        return "Enter a text value.";
      }
      break;

    default:
      return "Unsupported parameter type.";
  }

  if (spec.enum?.length && !spec.enum.includes(String(value))) {
    return "Select an allowed value.";
  }

  if (typeof value === "number") {
    if (spec.minimum !== undefined && value < spec.minimum) {
      return `Minimum value is ${spec.minimum}.`;
    }

    if (spec.maximum !== undefined && value > spec.maximum) {
      return `Maximum value is ${spec.maximum}.`;
    }
  }

  if (
    typeof value === "string" &&
    spec.max_length !== undefined &&
    spec.max_length > 0 &&
    value.length > spec.max_length
  ) {
    return `Maximum length is ${spec.max_length} characters.`;
  }

  return undefined;
}

export function widgetParameterErrors(
  specs: WidgetDefinition["parameters"],
  values: Record<string, unknown>,
): Record<string, string> {
  const errors: Record<string, string> = {};

  for (const [name, spec] of Object.entries(specs ?? {})) {
    const error = validateWidgetParameter(spec, values[name]);

    if (error) errors[name] = error;
  }

  for (const name of Object.keys(values)) {
    if (!Object.prototype.hasOwnProperty.call(specs ?? {}, name)) {
      errors[name] = "Unknown parameter.";
    }
  }

  return errors;
}
