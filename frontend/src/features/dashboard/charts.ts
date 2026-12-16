import { use } from 'echarts/core'
import { GaugeChart, LineChart, PieChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { LabelLayout } from 'echarts/features'
import { CanvasRenderer } from 'echarts/renderers'

use([CanvasRenderer, LineChart, PieChart, GaugeChart, GridComponent, LegendComponent, TooltipComponent, LabelLayout])

export { graphic, init, type ECharts } from 'echarts/core'
export type { EChartsOption } from 'echarts'
