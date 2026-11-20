import axios from "axios";

export const KIND_LABELS = {
  permission: "permission denied",
  missing: "file vanished",
  busy: "file busy",
  other: "other errors",
};

export const EXPIRY_CHOICES = [
  { days: 0, label: "Forever" },
  { days: 30, label: "30 days" },
  { days: 90, label: "90 days" },
];

/** Hides errors from failure counts and notifications; rule is {source, pattern, kind?, expiresDays?}, pattern
 * in the same gitignore-style syntax Exclude uses (see describePattern in next/exclusions.js). */
export function addIgnoredError(rule) {
  return axios.post("/api/v1/ignored-errors", rule).then((r) => r.data);
}

export function listIgnoredErrors() {
  return axios.get("/api/v1/ignored-errors").then((r) => r.data.rules || []);
}

export function removeIgnoredError(id) {
  return axios.delete("/api/v1/ignored-errors/" + encodeURIComponent(id));
}

/** Rewrites an existing rule's pattern/kind/expiry in place; id keeps its identity. rule is {pattern, kind?,
 * expiresDays?} -- same shape addIgnoredError takes, minus source (not editable). */
export function editIgnoredError(id, rule) {
  return axios.put("/api/v1/ignored-errors/" + encodeURIComponent(id), rule).then((r) => r.data);
}
