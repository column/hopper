import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MotionConfig } from "motion/react";
import { RouterProvider } from "react-router";
import { TooltipProvider } from "@/components/ui/tooltip";
import { LiveProvider, useLive } from "~/api/live";
import { SignedOut } from "~/components/status/SignedOut";
import { router } from "./router";
import { useSystemTheme } from "./theme";

// The event stream says when data changes, so queries never go stale on a
// timer or on focus, and a failed read shows at once instead of retrying.
const queryClient = new QueryClient({
  defaultOptions: {
    queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false },
  },
});

export function App() {
  useSystemTheme();
  return (
    <QueryClientProvider client={queryClient}>
      <LiveProvider>
        <TooltipProvider>
          {/* Moves and slides stop when the system asks for reduced motion. */}
          <MotionConfig reducedMotion="user">
            <Page />
          </MotionConfig>
        </TooltipProvider>
      </LiveProvider>
    </QueryClientProvider>
  );
}

// Page is the queue, or why hopper up refuses this window.
function Page() {
  const { page } = useLive();
  return page === "refused" ? <SignedOut /> : <RouterProvider router={router} />;
}
