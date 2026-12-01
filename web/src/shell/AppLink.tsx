import type { AnchorHTMLAttributes, MouseEvent } from "react";
import { navigate } from "./navigation";

export type AppLinkProps = Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & { readonly href: string };

/**
 * A real anchor for same-origin app routes. A plain left click is handled in
 * the page (History API), so the shell does not reload. Modified clicks, middle
 * clicks and links that open elsewhere keep the browser's default behavior.
 */
export function AppLink({ href, onClick, target, ...rest }: AppLinkProps) {
  function handleClick(event: MouseEvent<HTMLAnchorElement>) {
    onClick?.(event);
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey ||
      (target !== undefined && target !== "_self")
    ) {
      return;
    }
    event.preventDefault();
    navigate(href);
  }
  return <a href={href} onClick={handleClick} target={target} {...rest} />;
}
