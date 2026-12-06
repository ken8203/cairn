local function toggle(args)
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
  for _, layer in ipairs(window.layers) do
    if layer.kind ~= "tiled" then
      for _, block in ipairs(layer.blocks) do
        local label = block.label or ""
        local mine = label == args.name or (args.name ~= args.label and starts(label, args.name .. " "))
        if args.close and (label == args.label or starts(label, args.prefix)) then
          rex.session.close_layer{ layer_id = layer.layer_id }
        elseif mine then
          if layer.state == "minimized" then
            rex.session.set_layer_state{ layer_id = layer.layer_id, state = "normal", focus = true }
            return "shown"
          end
          rex.session.set_layer_state{ layer_id = layer.layer_id, state = "minimized" }
          return "hidden"
        elseif label == args.label or starts(label, args.prefix) then
          rex.session.close_layer{ layer_id = layer.layer_id }
        end
      end
    end
  end
  if args.close then return "closed" end

  rex.session.new_layer{
    window_id = window.window_id,
    bounds = { 0.63, 0.03, 0.35, 0.94 },
    focus = true,
    layout = { block = { flavor = "com.superlogical.terminal.shell", label = args.name,
      options = { command = args.command } } },
  }
  return "opened"
end
