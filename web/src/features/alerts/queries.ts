import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";

import { api } from "@/api/client";
import { toApiError } from "@/api/errors";
import type { components } from "@/api/schema";

export const alertsQuery = queryOptions({
  queryKey: ["alerts"],
  queryFn: async () => {
    const { data, error } = await api.GET("/api/v1/alerts");
    if (!data) {
      throw toApiError(error);
    }
    return data;
  },
});

export function useSetAlerts() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: components["schemas"]["AlertInput"]) => {
      const { data, error } = await api.PUT("/api/v1/alerts", { body });
      if (!data) {
        throw toApiError(error);
      }
      return data;
    },
    // A load that started before this would otherwise land after it with the old settings.
    onSuccess: async (data) => {
      await queryClient.cancelQueries({ queryKey: alertsQuery.queryKey, exact: true });
      queryClient.setQueryData(alertsQuery.queryKey, data);
    },
  });
}

export function useRemoveAlerts() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const { error, response } = await api.DELETE("/api/v1/alerts");
      if (!response.ok) {
        throw toApiError(error);
      }
    },
    onSuccess: async () => {
      await queryClient.cancelQueries({ queryKey: alertsQuery.queryKey, exact: true });
      queryClient.setQueryData(alertsQuery.queryKey, { configured: false });
    },
  });
}

export function useTestAlerts() {
  return useMutation({
    mutationFn: async () => {
      const { error, response } = await api.POST("/api/v1/alerts/test");
      if (!response.ok) {
        throw toApiError(error);
      }
    },
  });
}

export const pushQuery = queryOptions({
  queryKey: ["alerts", "push"],
  queryFn: async () => {
    const { data, error } = await api.GET("/api/v1/alerts/push");
    if (!data) {
      throw toApiError(error);
    }
    return data;
  },
});

export function useAddPushDevice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: components["schemas"]["PushSubscription"]) => {
      const { data, error } = await api.POST("/api/v1/alerts/push", { body });
      if (!data) {
        throw toApiError(error);
      }
      return data;
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: pushQuery.queryKey }),
  });
}

export function useRemovePushDevice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.DELETE("/api/v1/alerts/push/{id}", { params: { path: { id } } });
      if (!response.ok) {
        throw toApiError(error);
      }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: pushQuery.queryKey }),
  });
}
