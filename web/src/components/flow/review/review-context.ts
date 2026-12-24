import { createContext, useContext } from "react";

/** What every comment of the open review needs to know. */
export interface ReviewState {
  workspace: string;
  /** The comment to go to, once it is drawn. */
  goal: string;
  reached: () => void;
}

export const ReviewContext = createContext<ReviewState>({ workspace: "", goal: "", reached: () => undefined });
export const useReview = () => useContext(ReviewContext);
