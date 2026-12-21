import type { NavLinkItem } from "@/svelte/lib/nav";
import type { Product } from "@/svelte/lib/nav";
export function linkActive(pathname: string, link: NavLinkItem) {
  if (link.end || link.to === "/") return pathname === link.to;
  return pathname === link.to || pathname.startsWith(`${link.to}/`);
}
export function productLinks(product: Product) {
  return product.groups.flatMap((group) => group.links);
}
export function ownsPath(pathname: string, link: NavLinkItem, siblings: NavLinkItem[]) {
  if (!linkActive(pathname, link)) return false;
  return !siblings.some((other) => other !== link && other.to.startsWith(`${link.to}/`) && linkActive(pathname, other));
}
