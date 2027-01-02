import { useUI } from "../../store/ui-store";

/** Shows something of the app itself: the dialog it is in goes, and what that was opened over. */
export function leaveTo(show: () => void) {
  const ui = useUI.getState();
  ui.setFlowDialog(null);
  ui.setWorkDialog(null);
  show();
}
