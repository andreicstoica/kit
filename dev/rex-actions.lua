local source = debug.getinfo(1, "S").source
-- Rex may report a raw path; stock Lua prefixes file sources with @.
if source:sub(1, 1) == "@" then source = source:sub(2) end
local directory = source:match("^(.*)/")
assert(directory and directory:sub(1, 1) == "/", "Load Kit actions from an absolute file path")
local runner = directory .. "/rex-action"
local home = os.getenv("HOME")
local kit = os.getenv("KIT_REX_BIN") or home .. "/.local/bin/kit"

local function loginCommand(shell, ...)
  return {
    "/usr/bin/env",
    "KIT_REX_BIN=" .. kit,
    "KIT_STATE_DIR=" .. (os.getenv("KIT_STATE_DIR") or home .. "/.config/kit"),
    "KIT_RUN_DIR=" .. (os.getenv("KIT_RUN_DIR") or home .. "/.config/kit/run"),
    "KIT_WORKSPACE_BACKEND=rex",
    "/bin/zsh", "-lic", shell, "kit-palette", ...,
  }
end

local function focusedDirectory(ctx)
  if ctx.session_id and ctx.block_id then
    local terminal = rex.block.call("com.superlogical.terminal", "pwd", {session_id=ctx.session_id, block_id=ctx.block_id})
    if terminal and terminal.pwd and terminal.pwd ~= "" then return terminal.pwd end
  end
  return home
end

local function prompt(answer, reason, detail)
  if answer == nil and reason ~= "cancelled" then
    error("Kit design prompt: " .. (detail or reason or "no answer"), 0)
  end
  return answer
end

local function designPlan(cwd, name)
  -- Login files can write to stdout. Keep the JSON on its own descriptor.
  local command = loginCommand('exec "$KIT_REX_BIN" "$@" >&3',
    "design", "--non-interactive", "--dry-run", "--json", "--db=shared", "--", name)
  local result, err = rex.exec({"/bin/sh", "-c", 'exec "$@" 3>&1 >/dev/null', "kit-palette", unpack(command)},
    {cwd = cwd, timeout = 8})
  if not result then error(err, 0) end
  if result.timed_out then error("Kit design validation timed out", 0) end
  if not result.ok then error(result.stderr:match("%S.*") or "Kit design validation failed", 0) end
  local plan = rex.json.decode(result.stdout)
  if type(plan) ~= "table" or type(plan.name) ~= "string" or
      type(plan.path) ~= "string" or type(plan.postgres_available) ~= "boolean" then
    error("Kit design needs an updated Kit binary. Run make install from the Kit checkout.", 0)
  end
  return plan
end

rex.action{
  name = "kit_design",
  title = "Kit design (new workspace)",
  description = "Set up a workspace and open it in Rex",
  category = "Kit",
  keywords = "kit design new workspace create workspace",
  args = {},
  run = function(ctx)
    if not rex.ui or type(rex.exec.start) ~= "function" then
      error("Update Rex to use Kit design from the command palette", 0)
    end
    local name = prompt(rex.ui.input{title = "Feature name", placeholder = "voice-agent", confirm = "Continue"})
    if name == nil then return end

    local cwd = focusedDirectory(ctx)
    local plan = designPlan(cwd, name)
    local options = {
      {id = "frontend", title = "Reuse frontend packages", icon = "package", selected = true},
    }
    if plan.graphite then
      table.insert(options, {id = "graphite", title = "Track branch in Graphite", icon = "branch", selected = true})
    end
    local optionsSelected = prompt(rex.ui.pick{
      title = "Set up " .. plan.name, items = options, multiple = true, confirm = "Continue",
    })
    if optionsSelected == nil then return end

    local createChoices = {
      {id = "shared", title = "Create and open", subtitle = "Use the shared local database", icon = "terminal"},
    }
    if plan.postgres_available then
      table.insert(createChoices, {
        id = "copy", title = "Create with a database copy", icon = "database",
        subtitle = "Opens in Rex when ready. A full dump can take longer.",
      })
    end
    table.insert(createChoices, {id = "cancel", title = "Cancel"})
    local database = prompt(rex.ui.pick{title = "Create " .. plan.name .. " in Rex", items = createChoices})
    if database == nil or database == "cancel" then return end

    local selected = {}
    for _, id in ipairs(optionsSelected) do selected[id] = true end
    local flags = {
      "--backend-deps",
      "--symlink-frontend=" .. tostring(selected.frontend or false),
      "--graphite=" .. tostring(selected.graphite or false),
      "--db=" .. database,
    }
    if database == "copy" then
      table.insert(flags, "--allow-pg-dump")
    end

    -- A DB copy or backend install can outlast Rex's action deadline.
    local command = loginCommand('exec "$@"', "/bin/sh", runner, "design-create", name, plan.name, unpack(flags))
    local handle, err = rex.exec.start(command, {cwd = cwd, detach = true, stdout = false, stderr = false})
    if not handle then error(err, 0) end
    return {name = plan.name, path = plan.path, status = "creating"}
  end,
}

local actions = {
  {"wash", "Kit: Delete workspace", "Remove a workspace with Kit's interactive wizard"},
  {"play", "Kit: Start services", "Pick a workspace and start its services"},
  {"pause", "Kit: Stop services", "Pick a workspace and stop its services"},
  {"restart", "Kit: Restart services", "Run Kit's restart CLI with visible progress"},
  {"sync", "Kit: Sync workspaces", "Sync workspaces with the master checkout"},
  {"lineup", "Kit: Lineup", "Show every workspace and its status"},
  {"agents", "Kit: Agent status", "Show program status across all Rex sessions"},
  {"parked", "Kit: Parked workspaces", "Show parked workspaces"},
  {"park", "Kit: Park workspace", "Park the selected session's workspace"},
  {"resume", "Kit: Resume workspace", "Resume the selected session's parked workspace"},
  {"operation-log", "Kit: Operation log", "Show the selected workspace's operation log"},
}

for _, entry in ipairs(actions) do
  local verb, title, description = entry[1], entry[2], entry[3]
  rex.action{
    name = "kit_" .. verb:gsub("-", "_"),
    title = title,
    description = description,
    category = "Kit",
    keywords = "kit workspace " .. verb,
    args = {},
    run = function(ctx)
      if not ctx.session_id then error("Select a Rex session first", 0) end
      local window, err = rex.session.new_window{
        session_id = ctx.session_id,
        window_label = title,
        focus = true,
        layout = rex.layout.block{
          flavor = "com.superlogical.terminal.shell",
          options = {
            cwd = focusedDirectory(ctx),
            command = loginCommand('exec "$@"', "/bin/sh", runner, verb, ctx.session_id),
            shell = "none",
            exit = {on_completion=true},
          },
        },
      }
      if err then error(err, 0) end
      if ctx.origin == "palette" or ctx.origin == "key" then
        rex.client.queue("session.select", {session_id=ctx.session_id, window_id=window.window_id})
      end
      return window
    end,
  }
end
