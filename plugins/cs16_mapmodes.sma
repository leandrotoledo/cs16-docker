/*
 * cs16_mapmodes.sma — Per-map config loader, weapon restrictions, and aim instant respawn
 * Part of cs16-docker (MIT License)
 *
 * Why this exists:
 *   1. GoldSrc/ReHLDS does not natively execute maps/<mapname>.cfg; AMX Mod X loads
 *      addons/amxmodx/configs/maps/{prefix_<prefix>,<mapname>}.cfg via a 6.1s delayed
 *      task. Loading those same files immediately in plugin_cfg() (right after
 *      mapchangecfgfile "server.cfg" resets defaults) prevents a 6-second race window
 *      on map change where players spawn with the previous map's physics or weapons.
 *   2. AMX Mod X's restmenu.amxx only blocks buy menu purchases — it does not strip
 *      spawn pistols (USP/Glock) on maps like awp_map or he_glass, nor prevent picking
 *      up disallowed floor weapons. cs16_weapon_mode enforces the full loadout.
 *   3. Classic aim_* maps conventionally run instant respawn; cs16_instant_respawn
 *      respawns players cleanly via Ham_CS_RoundRespawn without requiring CSDM.
 */

#include <amxmodx>
#include <cstrike>
#include <fun>
#include <hamsandwich>

#define PLUGIN_NAME    "CS16 Map Modes"
#define PLUGIN_VERSION "1.0.0"
#define PLUGIN_AUTHOR  "cs16-docker"

#define TASK_LOADOUT_BASE 1000
#define TASK_RESPAWN_BASE 2000

enum WeaponMode
{
    MODE_NONE = 0,
    MODE_SCOUT_KNIFE,
    MODE_AWP_KNIFE,
    MODE_DEAGLE_KNIFE,
    MODE_HE_KNIFE,
    MODE_KNIFE
};

new g_pCvarWeaponMode;
new g_pCvarInstantRespawn;
new g_pCvarRespawnDelay;
new g_pCvarRespawnWeapons;

new g_pCvarGravity;
new g_pCvarAirAccel;
new g_pCvarFreezeTime;
new g_pCvarRoundTime;

new WeaponMode:g_ActiveMode = MODE_NONE;
new g_LastModeString[32];

static const g_BuyCommands[][] =
{
    "buy", "buyequip", "autobuy", "rebuy",
    "cl_autobuy", "cl_rebuy", "cl_setautobuy", "cl_setrebuy",
    "glock", "usp", "p228", "deagle", "elites", "fn57",
    "m3", "xm1014", "mac10", "tmp", "mp5", "ump45", "p90",
    "galil", "ak47", "scout", "sg552", "awp", "g3sg1",
    "famas", "m4a1", "aug", "sg550", "m249",
    "primammo", "secammo", "vest", "vesthelm",
    "flash", "hegren", "sgren", "nvgs", "defuser", "shield"
};

public plugin_init()
{
    register_plugin(PLUGIN_NAME, PLUGIN_VERSION, PLUGIN_AUTHOR);

    g_pCvarWeaponMode     = register_cvar("cs16_weapon_mode", "none");
    g_pCvarInstantRespawn = register_cvar("cs16_instant_respawn", "0");
    g_pCvarRespawnDelay   = register_cvar("cs16_respawn_delay", "1.5");
    g_pCvarRespawnWeapons = register_cvar("cs16_respawn_weapons", "none");

    g_pCvarGravity    = get_cvar_pointer("sv_gravity");
    g_pCvarAirAccel   = get_cvar_pointer("sv_airaccelerate");
    g_pCvarFreezeTime = get_cvar_pointer("mp_freezetime");
    g_pCvarRoundTime  = get_cvar_pointer("mp_roundtime");

    RegisterHam(Ham_Spawn, "player", "fw_PlayerSpawn_Post", 1);
    RegisterHam(Ham_Killed, "player", "fw_PlayerKilled_Post", 1);
    RegisterHam(Ham_AddPlayerItem, "player", "fw_AddPlayerItem_Pre", 0);

    register_event("HLTV", "ev_NewRound", "a", "1=0", "2=0");

    register_srvcmd("cs16_mode_status", "cmd_ModeStatus");
    register_srvcmd("cs16_player_weapons", "cmd_PlayerWeapons");
}

public plugin_cfg()
{
    // ReHLDS executes mapchangecfgfile ("server.cfg") right after plugin_cfg() to
    // tear down the previous map's cvars. Wait 0.5s so server.cfg resets defaults
    // first, then immediately apply prefix_<prefix>.cfg and <mapname>.cfg well
    // before AMX Mod X's built-in 6.1s delayed_load task.
    set_task(0.5, "task_LoadMapConfigs");
}

public task_LoadMapConfigs()
{
    new mapName[64], configsDir[128], cfgPath[256];
    get_mapname(mapName, charsmax(mapName));
    get_localinfo("amxx_configsdir", configsDir, charsmax(configsDir));
    if (!configsDir[0])
    {
        copy(configsDir, charsmax(configsDir), "addons/amxmodx/configs");
    }

    // 1. Prefix config (e.g. prefix_fy.cfg, prefix_aim.cfg, prefix_surf.cfg)
    new underscorePos = contain(mapName, "_");
    if (underscorePos > 0)
    {
        new prefix[32];
        copy(prefix, min(underscorePos, charsmax(prefix)), mapName);
        strtolower(prefix);
        formatex(cfgPath, charsmax(cfgPath), "%s/maps/prefix_%s.cfg", configsDir, prefix);
        if (file_exists(cfgPath))
        {
            server_cmd("exec %s", cfgPath);
            server_exec();
        }
    }

    // 2. Exact map config (e.g. scoutzknivez.cfg, awp_map.cfg, cs_deagle5.cfg)
    new mapLower[64];
    copy(mapLower, charsmax(mapLower), mapName);
    strtolower(mapLower);
    formatex(cfgPath, charsmax(cfgPath), "%s/maps/%s.cfg", configsDir, mapLower);
    if (file_exists(cfgPath))
    {
        server_cmd("exec %s", cfgPath);
        server_exec();
    }

    refresh_weapon_mode();
}

public client_disconnected(id)
{
    remove_task(TASK_LOADOUT_BASE + id);
    remove_task(TASK_RESPAWN_BASE + id);
}

public ev_NewRound()
{
    refresh_weapon_mode();
    for (new id = 1; id <= MAX_PLAYERS; id++)
    {
        remove_task(TASK_RESPAWN_BASE + id);
    }
}

refresh_weapon_mode()
{
    new modeStr[32];
    get_pcvar_string(g_pCvarWeaponMode, modeStr, charsmax(modeStr));
    trim(modeStr);
    strtolower(modeStr);

    if (equal(modeStr, g_LastModeString))
    {
        return;
    }
    copy(g_LastModeString, charsmax(g_LastModeString), modeStr);

    if (equal(modeStr, "scout_knife"))
        g_ActiveMode = MODE_SCOUT_KNIFE;
    else if (equal(modeStr, "awp_knife"))
        g_ActiveMode = MODE_AWP_KNIFE;
    else if (equal(modeStr, "deagle_knife"))
        g_ActiveMode = MODE_DEAGLE_KNIFE;
    else if (equal(modeStr, "he_knife"))
        g_ActiveMode = MODE_HE_KNIFE;
    else if (equal(modeStr, "knife"))
        g_ActiveMode = MODE_KNIFE;
    else
        g_ActiveMode = MODE_NONE;
}

bool:is_weapon_allowed(WeaponMode:mode, weaponId)
{
    if (mode == MODE_NONE)
        return true;

    if (weaponId == CSW_KNIFE || weaponId == CSW_C4)
        return true;

    switch (mode)
    {
        case MODE_SCOUT_KNIFE:  return (weaponId == CSW_SCOUT);
        case MODE_AWP_KNIFE:    return (weaponId == CSW_AWP);
        case MODE_DEAGLE_KNIFE: return (weaponId == CSW_DEAGLE);
        case MODE_HE_KNIFE:     return (weaponId == CSW_HEGRENADE);
        case MODE_KNIFE:        return false;
    }
    return true;
}

public client_command(id)
{
    refresh_weapon_mode();
    if (g_ActiveMode == MODE_NONE)
        return PLUGIN_CONTINUE;

    new cmd[32];
    read_argv(0, cmd, charsmax(cmd));
    strtolower(cmd);

    for (new i = 0; i < sizeof(g_BuyCommands); i++)
    {
        if (equal(cmd, g_BuyCommands[i]))
        {
            client_print(id, print_center, "Buying is restricted on this map.");
            return PLUGIN_HANDLED;
        }
    }
    return PLUGIN_CONTINUE;
}

public fw_AddPlayerItem_Pre(id, weaponEnt)
{
    refresh_weapon_mode();
    if (g_ActiveMode == MODE_NONE || !is_user_alive(id) || weaponEnt <= 0)
        return HAM_IGNORED;

    new weaponId = cs_get_weapon_id(weaponEnt);
    if (weaponId > 0 && !is_weapon_allowed(g_ActiveMode, weaponId))
    {
        SetHamReturnInteger(0);
        return HAM_SUPERCEDE;
    }
    return HAM_IGNORED;
}

public fw_PlayerSpawn_Post(id)
{
    if (!is_user_alive(id))
        return;

    refresh_weapon_mode();
    remove_task(TASK_RESPAWN_BASE + id);
    remove_task(TASK_LOADOUT_BASE + id);

    // Apply shortly after spawn so default pistols are already given and can be replaced cleanly.
    set_task(0.15, "task_ApplyLoadout", TASK_LOADOUT_BASE + id);
}

public task_ApplyLoadout(taskId)
{
    new id = taskId - TASK_LOADOUT_BASE;
    if (!is_user_alive(id))
        return;

    refresh_weapon_mode();

    if (g_ActiveMode != MODE_NONE)
    {
        strip_user_weapons(id);
        give_item(id, "weapon_knife");

        switch (g_ActiveMode)
        {
            case MODE_SCOUT_KNIFE:
            {
                give_item(id, "weapon_scout");
                cs_set_user_bpammo(id, CSW_SCOUT, 90);
            }
            case MODE_AWP_KNIFE:
            {
                give_item(id, "weapon_awp");
                cs_set_user_bpammo(id, CSW_AWP, 30);
            }
            case MODE_DEAGLE_KNIFE:
            {
                give_item(id, "weapon_deagle");
                cs_set_user_bpammo(id, CSW_DEAGLE, 35);
                cs_set_user_armor(id, 100, CS_ARMOR_VESTHELM);
            }
            case MODE_HE_KNIFE:
            {
                give_item(id, "weapon_hegrenade");
            }
            case MODE_KNIFE:
            {
                // Knife only; intentionally does not modify player HP (e.g. 35hp_2 sets 35 HP via entities).
            }
        }
        return;
    }

    // Optional auto-loadout for aim maps without floor weapons (e.g. aim_texture)
    new respawnWeaps[32];
    get_pcvar_string(g_pCvarRespawnWeapons, respawnWeaps, charsmax(respawnWeaps));
    trim(respawnWeaps);
    strtolower(respawnWeaps);

    if (equal(respawnWeaps, "rifles"))
    {
        new CsTeams:team = cs_get_user_team(id);
        if (team == CS_TEAM_T || team == CS_TEAM_CT)
        {
            strip_user_weapons(id);
            give_item(id, "weapon_knife");
            give_item(id, "weapon_deagle");
            cs_set_user_bpammo(id, CSW_DEAGLE, 35);
            if (team == CS_TEAM_T)
            {
                give_item(id, "weapon_ak47");
                cs_set_user_bpammo(id, CSW_AK47, 90);
            }
            else
            {
                give_item(id, "weapon_m4a1");
                cs_set_user_bpammo(id, CSW_M4A1, 90);
            }
            cs_set_user_armor(id, 100, CS_ARMOR_VESTHELM);
        }
    }
}

public fw_PlayerKilled_Post(victim, attacker, shouldgib)
{
    if (!get_pcvar_num(g_pCvarInstantRespawn))
        return;

    if (!is_user_connected(victim))
        return;

    new Float:delay = get_pcvar_float(g_pCvarRespawnDelay);
    if (delay < 0.2)
        delay = 0.2;

    remove_task(TASK_RESPAWN_BASE + victim);
    set_task(delay, "task_RespawnPlayer", TASK_RESPAWN_BASE + victim);
}

public task_RespawnPlayer(taskId)
{
    new id = taskId - TASK_RESPAWN_BASE;
    if (!get_pcvar_num(g_pCvarInstantRespawn))
        return;
    if (!is_user_connected(id) || is_user_alive(id))
        return;

    new CsTeams:team = cs_get_user_team(id);
    if (team != CS_TEAM_T && team != CS_TEAM_CT)
        return;

    ExecuteHamB(Ham_CS_RoundRespawn, id);
}

public cmd_ModeStatus()
{
    refresh_weapon_mode();

    new mapName[64], modeStr[32], respawnWeaps[32];
    get_mapname(mapName, charsmax(mapName));
    get_pcvar_string(g_pCvarWeaponMode, modeStr, charsmax(modeStr));
    get_pcvar_string(g_pCvarRespawnWeapons, respawnWeaps, charsmax(respawnWeaps));

    server_print(
        "[cs16_mapmodes] map=%s gravity=%d airaccelerate=%d freezetime=%.1f roundtime=%.2f weapon_mode=%s instant_respawn=%d respawn_weapons=%s",
        mapName,
        g_pCvarGravity ? get_pcvar_num(g_pCvarGravity) : 0,
        g_pCvarAirAccel ? get_pcvar_num(g_pCvarAirAccel) : 0,
        g_pCvarFreezeTime ? get_pcvar_float(g_pCvarFreezeTime) : 0.0,
        g_pCvarRoundTime ? get_pcvar_float(g_pCvarRoundTime) : 0.0,
        modeStr,
        get_pcvar_num(g_pCvarInstantRespawn),
        respawnWeaps
    );
    return PLUGIN_HANDLED;
}

public cmd_PlayerWeapons()
{
    new players[MAX_PLAYERS], num;
    get_players(players, num, "a");

    server_print("[cs16_mapmodes] alive_players=%d", num);
    for (new i = 0; i < num; i++)
    {
        new id = players[i];
        new name[32];
        get_user_name(id, name, charsmax(name));
        new hp = get_user_health(id);
        new weapons[32], wnum;
        get_user_weapons(id, weapons, wnum);

        new list[256];
        new len = 0;
        for (new w = 0; w < wnum; w++)
        {
            new wname[32];
            get_weaponname(weapons[w], wname, charsmax(wname));
            len += formatex(list[len], charsmax(list) - len, "%s%s", (w > 0) ? "," : "", wname);
        }
        server_print("  #%d %s hp=%d weapons=[%s]", id, name, hp, list);
    }
    return PLUGIN_HANDLED;
}
