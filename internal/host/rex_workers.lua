-- Prints, as JSON, what the sessions labelled in rex.args.names are doing: for each of
-- their terminal blocks, whether its program still runs and the status records programs
-- in it reported (OSC 7501).
local T = "com.superlogical.terminal"

local wanted = {}
for _, name in ipairs(rex.args.names) do wanted[name] = true end

local sessions = {}
for _, s in ipairs(assert(rex.call("session.list")).sessions) do
  if wanted[s.label] then
    -- Labels aren't unique, and sessions sharing one are reported together.
    local found = sessions[s.label] or {}
    sessions[s.label] = found
    -- `rex do --all` is attached to no session, which the calls below need.
    if rex.call("session.attach", { session_id = s.session_id }) then
      local list = rex.call("session.list_blocks", { session_id = s.session_id })
      for _, b in ipairs(list and list.blocks or {}) do
        if b.creator_name == T then
          local at = { session_id = s.session_id, block_id = b.block_id }
          local process = rex.block.call(T, "process", at)
          local status = process and rex.block.call(T, "program_status", at)
          if status then
            local block = { running = process.child ~= nil }
            -- An empty table would encode as {}, which isn't a list.
            if #status.records > 0 then block.records = status.records end
            found.blocks = found.blocks or {}
            table.insert(found.blocks, block)
          end
        end
      end
    end
  end
end

print(rex.json.encode({ sessions = sessions }))
