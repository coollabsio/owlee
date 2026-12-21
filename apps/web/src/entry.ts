import { currentInterface, takeUrlSwitch } from "@/lib/interface";

takeUrlSwitch();
if (currentInterface() === "svelte") {
  void import("./svelte/main");
} else {
  void import("./main.tsx");
}
