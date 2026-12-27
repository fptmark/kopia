import { api } from "./api";

/** Lists the subdirectories of a path on the machine the server runs on. Empty path lists the server's home directory. */
export const listDirectory = (path) => api.post("/api/v1/paths/list", { path }).then((r) => r.data);

/** Makes one new folder named name inside the existing folder parent, on the machine the server runs on; resolves to its full path. */
export const createDirectory = (parent, name) =>
  api.post("/api/v1/paths/create", { parent, name }).then((r) => r.data.path);
