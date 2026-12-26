import { beforeEach } from "vitest";
import { trailStore } from "../src/next/trail";

// the breadcrumb trail is kept for the whole session, so every test starts with none
beforeEach(() => trailStore.reset());
