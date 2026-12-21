export function initials(label: string) {
  return label
    .split(" ")
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}
export function userColor(userId: string) {
  const hue = [...userId].reduce((total, character) => total + character.charCodeAt(0), 0) % 360;
  return `hsl(${hue} 55% 48%)`;
}
