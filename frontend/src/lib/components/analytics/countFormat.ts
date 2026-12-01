import { getLocale } from "../../i18n/index.js";

/**
 * The dashboard's count format: the full number with the app language's
 * digit grouping ("12,814"). The fork's dashboard keeps it instead of the
 * shared compact count format ("12.8K", "1.4万").
 */
export function formatCount(value: number): string {
  return value.toLocaleString(getLocale());
}
