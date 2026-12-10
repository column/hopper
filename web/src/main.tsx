import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app/App";
import { registerWorker } from "./lib/worker";
import "./index.css";

// A file dropped where nothing takes it would replace the page, terminals
// and all, with the file; the terminal shown takes images itself.
for (const type of ["dragover", "drop"]) {
  window.addEventListener(type, (e) => {
    if ((e as DragEvent).dataTransfer?.types.includes("Files")) e.preventDefault();
  });
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);

void registerWorker(navigator.serviceWorker);
