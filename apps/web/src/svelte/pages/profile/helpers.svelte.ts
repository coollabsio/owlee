import type { User } from "@/lib/api";
export function instanceAccess(user: User | undefined) {
  if (!user) return "…";
  if (user.root) return "Root";
  return user.installation_admin ? "Installation admin" : "None";
}
