import { createContext, type ReactNode } from "react";

/** The menu of the row a card stands in. The card draws it at the end of its first line (CardHead). */
export const CardMenu = createContext<ReactNode>(null);
