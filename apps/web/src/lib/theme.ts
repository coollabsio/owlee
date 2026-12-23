import { useSyncExternalStore } from "react";
import { getAppearance, subscribeAppearance } from "./appearance";
export * from "./appearance";

export function useAppearance() {
  return useSyncExternalStore(subscribeAppearance, getAppearance);
}
