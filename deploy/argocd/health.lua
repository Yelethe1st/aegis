-- Aegis writes observedGeneration on both status and the Ready condition.
local hs = {status = "Progressing", message = "Waiting for Aegis reconciliation"}
if obj.metadata.deletionTimestamp ~= nil then
  hs.message = "Application cleanup in progress"
  return hs
end
if obj.metadata.generation == nil or obj.status == nil or obj.status.observedGeneration ~= obj.metadata.generation then
  return hs
end
if obj.status.conditions ~= nil then
  for _, condition in ipairs(obj.status.conditions) do
    if condition.type == "Ready" and condition.observedGeneration == obj.metadata.generation then
      hs.message = condition.message or condition.reason or hs.message
      if condition.status == "True" then
        hs.status = "Healthy"
      elseif condition.status == "False" and
        (condition.reason == "InvalidSpec" or condition.reason == "ReconcileFailed" or condition.reason == "RolloutFailed") then
        hs.status = "Degraded"
      end
      return hs
    end
  end
end
return hs
