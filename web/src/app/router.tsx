import { createBrowserRouter } from "react-router";
import { QueuePage } from "~/pages/QueuePage";

export const router = createBrowserRouter([
  { path: "/", element: <QueuePage /> },
  { path: "/plans/:taskId", element: <QueuePage plan /> },
  { path: "/plans/:taskId/docs/:docId", element: <QueuePage plan /> },
  { path: "/tasks/:taskId", element: <QueuePage /> },
  { path: "/tasks/:taskId/docs/:docId", element: <QueuePage /> },
  { path: "/tasks/:taskId/review", element: <QueuePage review /> },
]);
