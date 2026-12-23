import { useQueryClient } from "@tanstack/svelte-query";
export const affected = [["domains"], ["sites"], ["link-hosts"]];
export function useRefresh() {
  const client = useQueryClient();
  return () =>
    Promise.all(
      affected.map((queryKey) => client.invalidateQueries({ queryKey })),
    );
}
