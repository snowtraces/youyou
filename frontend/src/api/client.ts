import { Service } from "../../bindings/github.com/snowtraces/youyou/internal/api/index.js";
import { createRealClient } from "./real";
import { MockBackend } from "./mock";
import type { YouyouEvent } from "./types";

type Promisify<T> = T extends (...args: infer A) => infer R ? (...args: A) => Promise<Awaited<R>> : never;

/** Same call signatures as the generated service, with plain Promises. */
export type YouyouApi = {
  [K in keyof typeof Service]: Promisify<(typeof Service)[K]>;
};

export interface YouyouClient extends YouyouApi {
  kind: "wails" | "mock";
  openExternalUrl(url: string): Promise<void>;
  subscribe(listener: (event: YouyouEvent) => void): () => void;
}

/** Explicit opt-in only: a real Wails launch never falls back to the mock. */
const mockEnabled = new URLSearchParams(window.location.search).get("mock") === "1";

export const isMockMode = mockEnabled;
export const api: YouyouClient = mockEnabled ? new MockBackend() : createRealClient();

export * from "./types";
