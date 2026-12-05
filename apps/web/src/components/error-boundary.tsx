import { Component, type ReactNode } from "react";
import { Button } from "@/components/ui";

type Props = { children: ReactNode; /** A new value clears the error, as when the user opens another page. */ resetKey?: string };

/** Shows a message with a Reload button instead of a blank page when rendering throws. */
export class ErrorBoundary extends Component<Props, { error: Error | null }> {
  state = { error: null as Error | null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidUpdate(previous: Props) {
    if (this.state.error && previous.resetKey !== this.props.resetKey) this.setState({ error: null });
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <div role="alert" className="grid min-h-80 place-items-center px-6 text-center">
        <div className="flex max-w-sm flex-col items-center gap-3">
          <h2 className="text-[0.875rem] font-medium text-[var(--ui-fg)]">Something went wrong</h2>
          <p className="text-[0.8125rem] text-[var(--ui-fg-faint)]">This page failed to show. Reloading often fixes it.</p>
          <Button variant="primary" onClick={() => window.location.reload()}>Reload</Button>
        </div>
      </div>
    );
  }
}
