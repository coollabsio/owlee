import { ChevronLeft, Download, Search4 as Search, SidebarLeft, SidebarRight2, X } from "reicon-react";
import { type SyntheticEvent, Suspense, useEffect, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { type Access, account, admin, allowed, home, manage, type NavLinkItem, type Product, products, settings } from "@/app/nav";
import { NewVersionNotice } from "@/app/NewVersionNotice";
import { SponsorReminder } from "@/app/SponsorReminder";
import { CommandPalette, modKeyLabel } from "@/components/command-palette";
import { ErrorBoundary } from "@/components/error-boundary";
import { ShortcutHelp } from "@/components/shortcut-help";
import { toggleTheme } from "@/lib/shortcuts";
import { IconTooltips } from "@/components/icon-tooltips";
import { ProfileMenu } from "@/components/profile-menu";
import { ScopeSwitcher } from "@/components/scope-switcher";
import { signOut } from "@/lib/api";
import { useAccess, useMe, useUpdateStatus } from "@/lib/me";
import { cn } from "@/lib/utils";

function linkActive(pathname: string, link: NavLinkItem) {
  if (link.end || link.to === "/") return pathname === link.to;
  return pathname === link.to || pathname.startsWith(`${link.to}/`);
}

function productLinks(product: Product) {
  return product.groups.flatMap((group) => group.links);
}

/** Active unless a deeper sibling matches, so Issues (/errors) is not lit on Apps (/errors/apps). */
function ownsPath(pathname: string, link: NavLinkItem, siblings: NavLinkItem[]) {
  if (!linkActive(pathname, link)) return false;
  return !siblings.some((other) => other !== link && other.to.startsWith(`${link.to}/`) && linkActive(pathname, other));
}

function NavItems({
  pathname,
  shown,
  onOpenProduct,
  onBack,
  onNavigate,
  access,
}: {
  access: Access;
  pathname: string;
  shown: Product | null;
  onOpenProduct: () => void;
  onBack: () => void;
  onNavigate?: () => void;
}) {
  // Only a change of the shown area animates, so the first load and moves inside an area stay still.
  const content = shown?.id ?? "root";
  const [lastContent, setLastContent] = useState(content);
  const [enter, setEnter] = useState<"forward" | "back" | null>(null);
  if (lastContent !== content) {
    setLastContent(content);
    setEnter(content === "root" ? "back" : "forward");
  }
  return (
    <ul
      key={content}
      className={cn(
        "flex flex-1 flex-col gap-0.5",
        enter === "forward" && "nav-swap-forward",
        enter === "back" && "nav-swap-back",
      )}
    >
      {shown ? (
        <>
          <li className="mb-1">
            <button
              type="button"
              className="menu-item menu-back"
              data-tip="Back to the main menu"
              aria-label="Back to the main menu"
              onClick={onBack}
            >
              <span className="menu-back-icon">
                <ChevronLeft className="size-3" />
              </span>
              <span className="menu-back-label">{shown.label}</span>
            </button>
          </li>
          {shown.groups.map((group, index) => (
            <li key={group.label ?? index}>
              {group.label ? <div className="nav-section mt-3">{group.label}</div> : null}
              <ul className="flex flex-col gap-0.5">
                {group.links.filter((link) => allowed(link, access)).map((link) => (
                  <li key={link.to}>
                    <NavLink
                      to={link.to}
                      end={link.end}
                      data-tip={link.label}
                      aria-label={link.label}
                      onClick={onNavigate}
                      className={cn("menu-item", ownsPath(pathname, link, productLinks(shown)) && "menu-item-active")}
                    >
                      <link.icon className="menu-item-icon" />
                      <span className="menu-item-label">{link.label}</span>
                    </NavLink>
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </>
      ) : (
        <>
          <li>
            <NavLink
              to={home.to}
              end
              data-tip={home.label}
              aria-label={home.label}
              onClick={onNavigate}
              className={({ isActive }) => cn("menu-item", isActive && "menu-item-active")}
            >
              <home.icon className="menu-item-icon" />
              <span className="menu-item-label">{home.label}</span>
            </NavLink>
          </li>
          {products.map((product) => {
            const links = productLinks(product);
            const first = links.find((link) => allowed(link, access));
            if (!first) return null;
            const active = links.some((link) => linkActive(pathname, link));
            return (
              <li key={product.id}>
                <NavLink
                  to={first.to}
                  data-tip={product.label}
                  aria-label={product.label}
                  onClick={() => {
                    onOpenProduct();
                    onNavigate?.();
                  }}
                  className={cn("menu-item", active && "menu-item-active")}
                >
                  <product.icon className="menu-item-icon" />
                  <span className="menu-item-label">{product.label}</span>
                </NavLink>
              </li>
            );
          })}
          <li>
            <div className="nav-section mt-3">Manage</div>
            <ul className="flex flex-col gap-0.5">
              {manage.map((link) => (
                <li key={link.to}>
                  <NavLink
                    to={link.to}
                    end={link.end}
                    data-tip={link.label}
                    aria-label={link.label}
                    onClick={onNavigate}
                    className={({ isActive }) => cn("menu-item", isActive && "menu-item-active")}
                  >
                    <link.icon className="menu-item-icon" />
                    <span className="menu-item-label">{link.label}</span>
                  </NavLink>
                </li>
              ))}
            </ul>
          </li>
          {access.admin ? (
            /* The install, not the workspace: it sits apart at the bottom. */
            <li className="mt-auto">
              <UpdateItem />
              <NavLink
                to="/admin"
                data-tip={admin.label}
                aria-label={admin.label}
                onClick={onNavigate}
                className={({ isActive }) => cn("menu-item menu-item-neutral", isActive && "menu-item-active")}
              >
                <admin.icon className="menu-item-icon" />
                <span className="menu-item-label">{admin.label}</span>
              </NavLink>
            </li>
          ) : null}
        </>
      )}
    </ul>
  );
}

/** Installation admins only: a newer Owlee release is out. Opens its GitHub release page. */
function UpdateItem() {
  const update = useUpdateStatus().data;
  if (!update?.latest_version || !update.release_url) return null;
  const label = `Update to v${update.latest_version}`;
  return (
    <a
      href={update.release_url}
      target="_blank"
      rel="noopener noreferrer"
      data-tip={label}
      aria-label={label}
      className="menu-item menu-item-active mb-0.5"
    >
      <Download className="menu-item-icon" />
      <span className="menu-item-label">{label}</span>
    </a>
  );
}

export function Shell() {
  const navigate = useNavigate();
  const location = useLocation();
  const me = useMe();
  const access = useAccess();
  const [open, setOpen] = useState(false);
  // Set by Back: the main menu shows until the page moves.
  const [mainMenu, setMainMenu] = useState(false);
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem("sidebarCollapsed") === "true");
  const [searchOpen, setSearchOpen] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);
  const showShortcuts = () => setHelpOpen(true);
  const [tooltip, setTooltip] = useState<{ text: string; x: number; y: number } | null>(null);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      const target = event.target as HTMLElement;
      const typing = target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName);
      const mod = event.metaKey || event.ctrlKey;
      const key = event.key.toLowerCase();
      if (mod && !event.shiftKey && !event.altKey && key === "k") {
        setHelpOpen(false);
        setSearchOpen((value) => !value);
      } else if (mod && !event.shiftKey && !event.altKey && key === ",") {
        setSearchOpen(false);
        setHelpOpen(false);
        navigate("/settings");
      } else if (mod && event.shiftKey && !event.altKey && key === "l") {
        toggleTheme();
      } else if (!mod && !event.altKey && !typing && key === "/") {
        setSearchOpen(true);
      } else if (!mod && !event.altKey && !typing && key === "?") {
        setSearchOpen(false);
        setHelpOpen(true);
      } else return;
      event.preventDefault();
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [navigate]);
  const views = [...products, settings, account, admin];
  const routeProduct = views.find((product) =>
    productLinks(product).some((link) => linkActive(location.pathname, link)),
  );
  const shown = mainMenu ? null : (routeProduct ?? null);

  useEffect(() => {
    setMainMenu(false);
  }, [location.pathname]);

  const searchButton = (onClick?: () => void) => (
    <div className="sidebar-search-wrap px-1 pb-3">
      <button
        type="button"
        className="menu-item sidebar-search"
        data-tip="Search"
        aria-label={`Search (${modKeyLabel} or /)`}
        onClick={() => {
          onClick?.();
          setSearchOpen(true);
        }}
      >
        <span className="flex min-w-0 items-center gap-2.5">
          <Search className="menu-item-icon sidebar-search-icon" />
          <span className="menu-item-label">Search</span>
        </span>
        <kbd>{modKeyLabel}</kbd>
      </button>
    </div>
  );

  /** The collapsed rail names the hovered or focused row, right of it. */
  function showTooltip(event: SyntheticEvent) {
    if (!collapsed) return;
    const row = (event.target as HTMLElement).closest<HTMLElement>(".menu-item");
    const text = row?.dataset.tip;
    if (!row || !text) return setTooltip(null);
    const rect = row.getBoundingClientRect();
    setTooltip({ text, x: rect.right + 4, y: rect.top + rect.height / 2 });
  }

  function toggleSidebar() {
    setCollapsed((value) => {
      localStorage.setItem("sidebarCollapsed", String(!value));
      return !value;
    });
  }

  async function logout() {
    await signOut();
    navigate("/login");
  }

  const nav = (onNavigate?: () => void) => (
    <NavItems
      pathname={location.pathname}
      shown={shown}
      onOpenProduct={() => setMainMenu(false)}
      onBack={() => setMainMenu(true)}
      onNavigate={onNavigate}
      access={access}
    />
  );

  return (
    <div className={cn("app-shell min-h-svh text-[var(--color-fg)]", collapsed && "is-collapsed")}>
      <div className="mobile-topbar sticky top-0 z-40 flex items-center justify-between gap-3 px-4 py-2.5 sm:px-6 lg:hidden">
        <div className="flex min-w-0 flex-1 items-center gap-2.5">
          <NavLink to="/" className="mobile-logo-tile" aria-label="Home">
            <Logo className="size-[1.125rem]" />
          </NavLink>
          <ScopeSwitcher topbar />
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <ProfileMenu user={me.data} onLogout={logout} compact />
          <button
            type="button"
            className="icon-button mobile-drawer-toggle"
            onClick={() => setOpen(true)}
            aria-label="Open menu"
            aria-expanded={open}
          >
            <SidebarRight2 className="size-5" />
          </button>
        </div>
      </div>

      {open ? (
        <div className="fixed inset-0 z-50 lg:hidden">
          <button className="absolute inset-0 bg-black/50" aria-label="Close menu" onClick={() => setOpen(false)} />
          <div className="app-drawer absolute inset-y-0 right-0 flex w-72 max-w-[85vw] flex-col shadow-[var(--ui-modal-shadow)]">
            <div className="flex shrink-0 justify-end px-2 pt-2">
              <button type="button" className="icon-button" onClick={() => setOpen(false)} aria-label="Close menu">
                <X className="size-4" />
              </button>
            </div>
            <div className="flex flex-1 flex-col overflow-y-auto px-3 pb-3">
              {searchButton(() => setOpen(false))}
              {nav(() => setOpen(false))}
            </div>
          </div>
        </div>
      ) : null}

      <aside
        className={cn(
          "app-sidebar fixed top-0 bottom-0 left-0 z-30 hidden flex-col transition-[width] duration-200 lg:flex",
          collapsed ? "sidebar-collapsed w-16" : "w-56",
        )}
      >
        {/* Outside the scrolling nav, so its menu is not clipped by the overflow. */}
        <div className="sidebar-header flex h-14 shrink-0 items-center px-3">
          <ScopeSwitcher />
        </div>
        <nav
          className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 pb-2"
          onMouseOver={showTooltip}
          onFocus={showTooltip}
          onMouseLeave={() => setTooltip(null)}
          onBlur={() => setTooltip(null)}
        >
          {searchButton()}
          {nav()}
        </nav>
        <div
          className={cn(
            "sidebar-footer flex shrink-0 items-center gap-1 px-3 py-2",
            collapsed && "flex-col",
          )}
        >
          <ProfileMenu user={me.data} onLogout={logout} />
          <button
            type="button"
            className="menu-item sidebar-toggle"
            title={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            aria-expanded={!collapsed}
            onClick={toggleSidebar}
          >
            <SidebarLeft className={cn("sidebar-toggle-icon", collapsed && "rotate-180")} aria-hidden="true" />
          </button>
        </div>
      </aside>

      <main
        className={cn(
          "app-main min-h-svh bg-[var(--ui-canvas)] px-5 py-6 transition-[margin] duration-200 sm:px-8 lg:px-10 lg:pt-7 lg:pb-10",
          collapsed ? "lg:ml-16" : "lg:ml-56",
        )}
      >
        <div className="app-content mx-auto w-full max-w-[87.5rem]">
          <ErrorBoundary resetKey={location.pathname}>
            <Suspense fallback={null}>
              <Outlet />
            </Suspense>
          </ErrorBoundary>
        </div>
      </main>
      {collapsed && tooltip ? (
        <div className="sidebar-tooltip" style={{ left: tooltip.x, top: tooltip.y }}>
          {tooltip.text}
        </div>
      ) : null}
      <CommandPalette open={searchOpen} onClose={() => setSearchOpen(false)} onShowShortcuts={showShortcuts} />
      <ShortcutHelp open={helpOpen} onClose={() => setHelpOpen(false)} />
      <IconTooltips />
      <SponsorReminder />
      <NewVersionNotice />
    </div>
  );
}

export function Logo({ className }: { className?: string }) {
  return (
    <img
      src="/favicon.svg"
      alt="Owlee"
      draggable={false}
      className={cn("size-6 shrink-0", className)}
    />
  );
}
