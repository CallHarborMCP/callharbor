import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { ConfirmGroup } from "./ConfirmGroup";

function renderConfirm(overrides: Partial<Parameters<typeof ConfirmGroup>[0]> = {}) {
  const onConfirm = vi.fn();
  const onCancel = vi.fn();
  render(
    <ConfirmGroup
      label="Revoke access for alice"
      body="This cannot be undone."
      confirmLabel="Revoke access"
      cancelLabel="Keep access"
      onConfirm={onConfirm}
      onCancel={onCancel}
      {...overrides}
    />,
  );
  return { group: screen.getByRole("group", { name: "Revoke access for alice" }), onConfirm, onCancel };
}

describe("ConfirmGroup", () => {
  afterEach(() => {
    cleanup();
  });

  it("is a labelled group whose body describes the action", () => {
    const { group } = renderConfirm();
    expect(group).toHaveAttribute("aria-describedby");
    expect(within(group).getByText("This cannot be undone.")).toBeInTheDocument();
  });

  it("moves focus to the safe button when it opens, never to the destructive one", () => {
    const { group } = renderConfirm();
    expect(within(group).getByRole("button", { name: "Keep access" })).toHaveFocus();
    expect(within(group).getByRole("button", { name: "Revoke access" })).not.toHaveFocus();
  });

  it("calls onConfirm only when the destructive button is pressed", () => {
    const { group, onConfirm, onCancel } = renderConfirm();
    fireEvent.click(within(group).getByRole("button", { name: "Revoke access" }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(onCancel).not.toHaveBeenCalled();
  });

  it("calls onCancel when the safe button is pressed", () => {
    const { group, onConfirm, onCancel } = renderConfirm();
    fireEvent.click(within(group).getByRole("button", { name: "Keep access" }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("cancels on Escape without confirming", () => {
    const { group, onConfirm, onCancel } = renderConfirm();
    fireEvent.keyDown(group, { key: "Escape" });
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("ignores other keys", () => {
    const { group, onConfirm, onCancel } = renderConfirm();
    fireEvent.keyDown(group, { key: "Enter" });
    expect(onCancel).not.toHaveBeenCalled();
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("disables both buttons while busy", () => {
    const { group, onConfirm, onCancel } = renderConfirm({ busy: true });
    const confirm = within(group).getByRole("button", { name: "Revoke access" });
    const cancel = within(group).getByRole("button", { name: "Keep access" });
    expect(confirm).toBeDisabled();
    expect(cancel).toBeDisabled();
    fireEvent.click(confirm);
    expect(onConfirm).not.toHaveBeenCalled();
    expect(onCancel).not.toHaveBeenCalled();
  });
});
