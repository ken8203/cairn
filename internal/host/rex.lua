local function toggle(args)
  local terminal = "com.superlogical.terminal"
  local dock_share = 0.28

  local view, err = rex.session.view{}
  if not view then error(err) end

  local window
  for _, w in ipairs(view.windows) do
    for _, layer in ipairs(w.layers) do
      for _, block in ipairs(layer.blocks) do
        if block.block_id == args.block then window = w end
      end
    end
  end
  if not window then error("no window holds " .. args.block) end

  local function starts(s, prefix) return s:sub(1, #prefix) == prefix end

  -- Someone's own tiled terminal may be called cairn too, so a docked panel is one
  -- whose terminal was started with cairn.
  local function runs_cairn(block)
    local process = rex.block.call(terminal, "process", { block_id = block.block_id })
    return process and process.child and process.child.name == args.command[1]:match("[^/]+$")
  end

  local function remember(mode)
    local f = io.open(args.mode_file, "w")
    if f then f:write(mode, "\n") f:close() end
  end

  local function remembered()
    local f = io.open(args.mode_file)
    if not f then return "float" end
    local mode = f:read("*l")
    f:close()
    return mode
  end

  local mode
  for _, layer in ipairs(window.layers) do
    local docked = layer.kind == "tiled"
    for _, block in ipairs(layer.blocks) do
      local label = block.label or ""
      if (label == args.label or starts(label, args.prefix)) and (not docked or runs_cairn(block)) then
        local mine = label == args.name or (args.name ~= args.label and starts(label, args.name .. " "))
          or block.block_id == args.block
        mode = docked and "dock" or "float"
        remember(mode)
        if mine and not docked and not args.close then
          if layer.state == "minimized" then
            rex.session.set_layer_state{ layer_id = layer.layer_id, state = "normal", focus = true }
            return "shown"
          end
          rex.session.set_layer_state{ layer_id = layer.layer_id, state = "minimized" }
          return "hidden"
        end
        local zoomed = window.tiled_zoomed_block_id
        if mine and docked and not args.close and zoomed and zoomed ~= block.block_id then
          rex.session.focus_block{ block_id = block.block_id }
          return "shown"
        end
        if docked then
          rex.call("block.close", { session_id = view.session_id, block_id = block.block_id })
        else
          rex.session.close_layer{ layer_id = layer.layer_id }
        end
        if mine and not args.close then return "hidden" end
      end
    end
  end
  if args.close then return "closed" end

  local layout = { block = { flavor = terminal .. ".shell", label = args.name,
    options = { command = args.command } } }

  -- Closing a panel above may have changed the layout.
  local function tiled()
    for _, w in ipairs(rex.session.view{}.windows) do
      if w.window_id == window.window_id then
        for _, layer in ipairs(w.layers) do
          if layer.kind == "tiled" then return layer.layout, w end
        end
      end
    end
  end

  local top, now = tiled()
  if (mode or remembered()) == "dock" and top and (top.split or top.block_id) then
    local opened, failed = rex.session.new_split{
      anchor_id = top.split and top.split.split_id or top.block_id,
      direction = "horizontal", side = "after", ratio = 1 - dock_share,
      -- A zoomed pane would hide it, and focus ends the zoom.
      focus = now.tiled_zoomed_block_id ~= nil,
      layout = layout,
    }
    if not opened then error(failed) end
    -- The app's Autobalance setting evens the panes out a moment after one opens, but
    -- keeps a border moved since.
    local beside = top
    while beside.split do beside = beside.split.before end
    for _ = 1, 20 do
      -- An init.lua action has no rex.sleep; only a rex do script does.
      rex.exec{ "/bin/sleep", "0.05" }
      local root = tiled()
      if not root or not root.split then break end
      if math.abs(root.split.ratio - (1 - dock_share)) > 0.01 then
        rex.session.resize_pane{ direction = "horizontal", before_block_id = beside.block_id,
          after_block_id = opened.block_ids[1], ratio = 1 - dock_share }
        break
      end
    end
    return "opened"
  end

  local opened, failed = rex.session.new_layer{
    window_id = window.window_id,
    bounds = { 0.63, 0.03, 0.35, 0.94 },
    focus = true,
    layout = layout,
  }
  if not opened then error(failed) end
  return "opened"
end
