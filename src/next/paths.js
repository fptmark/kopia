import { api } from "./api";

/** Lists the subdirectories of a path on the machine the server runs on. Empty path lists the server's home directory. */
export const listDirectory = (path) => api.post("/api/v1/paths/list", { path }).then((r) => r.data);
