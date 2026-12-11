import type { Answer, PRView, Request } from "~/api/client";
import { CardText } from "./common";
import { Grant } from "./Grant";
import { Done } from "./Done";
import { Close, Merge, Reviewers } from "./PRCards";
import { ErrorCard } from "./Error";
import { ProblemNotice } from "./ProblemNotice";
import { Question } from "./Question";
import { Review } from "./Review";
import { type OutputTarget, Run } from "./Run";

interface Props {
  request: Request;
  active: boolean;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
  onExecuting: (target: OutputTarget) => void;
  onOpen: (target: OutputTarget) => void;
  // Called once a run has nothing left to approve: onApproved when Ben
  // approved the rest, else onDecided.
  onDecided?: () => void;
  onApproved?: () => void;
  // pr is the task's PR, for the PR cards' live CI.
  pr?: PRView;
}

// RequestCard is one request, answered with its keys while active.
export function RequestCard({ request, active, onAnswer, onExecuting, onOpen, onDecided, onApproved, pr }: Props) {
  const submit = (a: Answer) => onAnswer(request, a);
  switch (request.type) {
    case "question":
      return <Question request={request} active={active} submit={submit} />;
    case "review":
      return <Review request={request} active={active} submit={submit} />;
    case "reviewers":
      return <Reviewers request={request} active={active} submit={submit} pr={pr} />;
    case "merge":
      return <Merge request={request} active={active} submit={submit} pr={pr} />;
    case "close":
      return <Close request={request} active={active} submit={submit} />;
    case "done":
      return <Done request={request} active={active} submit={submit} />;
    case "error":
      return <ErrorCard request={request} active={active} submit={submit} />;
    case "problem":
      return <ProblemNotice request={request} active={active} submit={submit} />;
    case "run":
      return <Run request={request} active={active} onExecuting={onExecuting} onOpen={onOpen} onDecided={onDecided} onApproved={onApproved} />;
    case "run_grant":
      return <Grant request={request} active={active} onDecided={onDecided} />;
    default:
      return <CardText>{request.title}</CardText>;
  }
}
