import { api } from "./api";

export const loadRepoStatus = () => api.get("/api/v1/repo/status").then((r) => r.data);
export const disconnectRepo = () => api.post("/api/v1/repo/disconnect", {});
export const setRepoDescription = (description) =>
  api.post("/api/v1/repo/description", { description }).then((r) => r.data);

/** Live vs. pending-deletion bytes, read straight from the content index -- fast enough to call on demand. */
export const loadContentStats = () => api.get("/api/v1/repo/content-stats").then((r) => r.data);

/** The rows of facts shown for a connected repository; a server repository has no storage details. */
export function repoFacts(status) {
  if (status.apiServerURL) {
    return [["Server URL", status.apiServerURL]];
  }
  return [
    ["Config file", status.configFile],
    ["Storage provider", status.storage],
    ["Encryption", status.encryption],
    ["Hash", status.hash],
    ["Splitter", status.splitter],
    ["Repository format", status.formatVersion],
    [
      "Error correction",
      status.eccOverheadPercent > 0 ? `${status.ecc || ""} ${status.eccOverheadPercent}%`.trim() : "Disabled",
    ],
    ["Internal compression", status.supportsContentCompression ? "yes" : "no"],
  ];
}
