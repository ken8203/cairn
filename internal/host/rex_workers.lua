local T = "com.superlogical.terminal"

local wanted
if rex.args.names then
  wanted = {}
  for _, name in ipairs(rex.args.names) do wanted[name] = true end
end

local sessions = {}
for _, s in ipairs(assert(rex.call("session.list")).sessions) do
  local label = s.label or ""
  if not wanted or wanted[label] then
    -- Labels aren't unique, and sessions sharing one are reported together.
    local found = sessions[label] or {}
    sessions[label] = found
    -- `rex do --all` is attached to no session, which the calls below need.
    local attached = rex.call("session.attach", { session_id = s.session_id })
    if attached then
      -- A session with no window has no list of them.
      for _, w in ipairs(attached.view.windows or {}) do
        found.windows = found.windows or {}
        table.insert(found.windows, { session_id = s.session_id, label = w.label, focused_block_id = w.focused_block_id })
      end
      local list = rex.call("session.list_blocks", { session_id = s.session_id })
      for _, b in ipairs(list and list.blocks or {}) do
        if b.creator_name == T then
          local at = { session_id = s.session_id, block_id = b.block_id }
          local process = rex.block.call(T, "process", at)
          local status = process and rex.block.call(T, "program_status", at)
          if status then
            local block = { session_id = s.session_id, block_id = b.block_id, running = process.child ~= nil }
            if process.child then block.pid = process.child.pid end
            local processes = {}
            local function add(p)
              if p then table.insert(processes, { pid = p.pid, name = p.name }) end
            end
            add(process.child)
            add(process.foreground)
            -- Those between the two, left out when there are none.
            for _, p in ipairs(process.ancestors or {}) do add(p) end
            -- An empty table would encode as {}, which isn't a list.
            if #processes > 0 then block.processes = processes end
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
