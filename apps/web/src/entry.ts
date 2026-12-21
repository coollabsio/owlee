// Dev only. Keep the choice per tab and remove it before either router reads the URL.
const url = new URL(location.href);
const ui = url.searchParams.get("ui");
if (ui === "react" || ui === "svelte") {
  sessionStorage.setItem("owlee:ui", ui);
  url.searchParams.delete("ui");
  history.replaceState(history.state, "", url);
}
if (sessionStorage.getItem("owlee:ui") === "svelte") {
  void import("./svelte/main");
} else {
  void import("./main.tsx");
}
