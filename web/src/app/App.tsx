import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "react-router";
import { TooltipProvider } from "@/components/ui/tooltip";
import { LiveProvider } from "~/api/live";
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
          <RouterProvider router={router} />
        </TooltipProvider>
      </LiveProvider>
    </QueryClientProvider>
  );
}
