import type { ReactNode } from "react";
import { Navigate, useLocation } from "react-router";
import { type Access, account, admin, settings } from "@/app/nav";
import { useDocumentTitle } from "@/components/ui";
import { useAccess, useMe } from "@/lib/me";

const areas = [settings, account, admin];

/** One settings view. Sends a user without the access to the workspace settings; the server enforces it anyway. */
export function SettingsView({
  title,
  requires,
  children,
}: {
  title: string;
  requires?: keyof Access;
  children: ReactNode;
}) {
  const me = useMe();
  const access = useAccess();
  const { pathname } = useLocation();
  useDocumentTitle(title);
  const area = areas.find((product) =>
    product.groups.some((group) => group.links.some((link) => pathname === link.to || pathname.startsWith(`${link.to}/`))),
  );
  if (requires && me.isPending) return null;
  if (requires && !access[requires]) return <Navigate to="/settings" replace />;
  return (
    <div className="flex w-full flex-col gap-6">
      <header className="settings-header">
        {area ? (
          <>
            <area.icon className="size-[15px] shrink-0" aria-hidden="true" />
            <span className="settings-header-area">{area.label}</span>
            <span aria-hidden="true">/</span>
          </>
        ) : null}
        <h1>{title}</h1>
      </header>
      {children}
    </div>
  );
}

export function Item({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</dt>
      <dd className="mt-1 truncate text-[0.8125rem] text-[var(--ui-fg)]">{children}</dd>
    </div>
  );
}
