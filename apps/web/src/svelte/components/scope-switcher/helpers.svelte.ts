export function useMenu(onClose?: () => void) {
  let open = $state(false);
  let root = $state<HTMLDivElement | null>(null);
  const close = () => {
    open = false;
    onClose?.();
  };

  $effect(() => {
    if (!open) return;
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.stopPropagation();
        close();
      }
    }
    function onPointer(event: PointerEvent) {
      if (!root?.contains(event.target as Node)) close();
    }
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointer);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointer);
    };
  });
  return {
    get open() {
      return open;
    },
    get root() {
      return root;
    },
    set root(v) {
      root = v;
    },
    close,
    toggle: () => (open ? close() : (open = true)),
  };
}
