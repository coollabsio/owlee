import { Brush, ChevronDown, Logout, User as UserIcon } from "reicon-react";
import { type CSSProperties, useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router";
import type { User } from "@/lib/api";
import { cn } from "@/lib/utils";

function initials(label: string) {
  return label
    .split(" ")
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}

/** A stable hue per user, as in Orbit, so the avatar tint tells people apart. */
function userColor(userId: string) {
  const hue = [...userId].reduce((total, character) => total + character.charCodeAt(0), 0) % 360;
  return `hsl(${hue} 55% 48%)`;
}

/** The initials on the user's tint, as in the account menu. For lists of people. */
export function UserAvatar({ id, name }: { id: string; name: string }) {
  return (
    <span className="profile-avatar is-tinted is-row" style={{ "--avatar-color": userColor(id) } as CSSProperties} aria-hidden="true">
      {initials(name)}
    </span>
  );
}

export function ProfileMenu({
  user,
  onLogout,
  onNavigate,
  compact = false,
}: {
  user?: User;
  onLogout: () => Promise<void>;
  onNavigate?: () => void;
  /** Avatar and chevron with the menu opening down, for the mobile top bar. */
  compact?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [loggingOut, setLoggingOut] = useState(false);
  const [logoutFailed, setLogoutFailed] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const panelId = useId();
  const name = user?.display_name || "Account";
  const avatarStyle = user ? ({ "--avatar-color": userColor(user.id) } as CSSProperties) : undefined;

  function close() {
    setOpen(false);
    setLogoutFailed(false);
  }

  function go() {
    close();
    onNavigate?.();
  }

  async function logout() {
    setLoggingOut(true);
    setLogoutFailed(false);
    try {
      await onLogout();
      close();
      onNavigate?.();
    } catch {
      setLogoutFailed(true);
    } finally {
      setLoggingOut(false);
    }
  }

  useEffect(() => {
    if (!open) return;
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.stopPropagation();
        close();
      }
    }
    function onPointer(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) close();
    }
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointer);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointer);
    };
  }, [open]);

  return (
    <div className={cn("profile-menu", compact && "is-compact")} ref={root}>
      <button
        type="button"
        className="button profile-trigger"
        title={name}
        aria-label={`Account menu for ${name}`}
        aria-haspopup="true"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => (open ? close() : setOpen(true))}
      >
        <span className={cn("profile-avatar", user && "is-tinted")} style={avatarStyle} aria-hidden="true">
          {initials(user?.display_name || user?.email || "A")}
        </span>
        <span className="profile-trigger-name">{name}</span>
        <ChevronDown className={cn("profile-chevron", open && "is-open")} aria-hidden="true" />
      </button>
      {open ? (
        <div id={panelId} className="profile-menu-panel">
          <div className="profile-menu-identity">
            <div className="profile-menu-name">{name}</div>
            {user?.email ? <div className="profile-menu-email">{user.email}</div> : null}
          </div>
          <div className="profile-menu-divider" />
          <Link className="listbox-option" to="/profile" onClick={go}>
            <span className="flex items-center gap-2">
              <UserIcon className="size-4 opacity-80" />
              Account settings
            </span>
          </Link>
          <Link className="listbox-option" to="/profile/appearance" onClick={go}>
            <span className="flex items-center gap-2">
              <Brush className="size-4 opacity-80" />
              Appearance
            </span>
          </Link>
          <div className="profile-menu-divider" />
          <button type="button" className="listbox-option is-danger" disabled={loggingOut} onClick={() => void logout()}>
            <span className="flex items-center gap-2">
              <Logout className="size-4 opacity-90" />
              {loggingOut ? "Logging out…" : "Log out"}
            </span>
          </button>
          {logoutFailed ? (
            <p className="px-2 py-1.5 text-xs text-[var(--color-error)]" role="alert">
              Could not log out. Please try again.
            </p>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
